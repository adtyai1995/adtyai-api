package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRound7BatchBModelDB(t *testing.T, models ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(models...))
	origDB := DB
	DB = db
	t.Cleanup(func() { DB = origDB })
	return db
}

func TestRound7P1_04_BatchDeleteChannelsSortsAndDeletesCleanly(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &Channel{}, &Ability{})
	require.NoError(t, db.Create(&Channel{Id: 10, Name: "c10", Group: "default", Models: "gpt-4o", Status: common.ChannelStatusEnabled}).Error)
	require.NoError(t, db.Create(&Channel{Id: 3, Name: "c3", Group: "default", Models: "gpt-4o", Status: common.ChannelStatusEnabled}).Error)
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "gpt-4o", ChannelId: 10, Enabled: true}).Error)
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "gpt-4o", ChannelId: 3, Enabled: true}).Error)

	deleted, err := BatchDeleteChannels([]int{10, 3, 10, -1, 0})
	require.NoError(t, err)
	assert.Equal(t, int64(2), deleted)

	var remainingCh, remainingAb int64
	require.NoError(t, db.Model(&Channel{}).Count(&remainingCh).Error)
	require.NoError(t, db.Model(&Ability{}).Count(&remainingAb).Error)
	assert.Zero(t, remainingCh)
	assert.Zero(t, remainingAb)
}

func TestRound7P1_05_ManualTopUpBlockedByReversalOrNeverCreditedOrphan(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &User{}, &PaymentOrder{}, &PaymentOrphanEvent{})
	require.NoError(t, db.Create(&User{Id: 71, Username: "r7u1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	q10 := int64(10 * common.QuotaPerUnit)
	ord := &PaymentOrder{
		TradeNo: "R7_ORD_REV", UserId: 71, Provider: PaymentProviderAdtyEpay, Method: "alipay",
		FaceUSD: decimal.NewFromInt(10), CreditQuota: q10,
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(ord).Error)

	// 1. Undismissed reversal orphan blocks manual completion.
	rev := &PaymentOrphanEvent{
		EventID: "reversal:epay-query:R7_ORD_REV", Provider: PaymentProviderAdtyEpay,
		ReferenceID: "R7_ORD_REV", Status: PaymentOrphanStatusPendingReview,
	}
	require.NoError(t, db.Create(rev).Error)
	_, _, _, err := CompleteAdtyTopUpTx(db, "R7_ORD_REV", AdtyPaymentFacts{
		Provider: PaymentProviderAdtyEpay, Method: "alipay", Source: AdtyPaymentSourceManual, OperatorId: 1,
	})
	require.ErrorIs(t, err, ErrTopUpStatusInvalid)

	// 2. Terminal never_credited orphan also blocks manual completion.
	require.NoError(t, db.Model(rev).Updates(map[string]any{"event_id": "notify:R7_ORD_REV", "status": PaymentOrphanStatusNeverCredited}).Error)
	_, _, _, err = CompleteAdtyTopUpTx(db, "R7_ORD_REV", AdtyPaymentFacts{
		Provider: PaymentProviderAdtyEpay, Method: "alipay", Source: AdtyPaymentSourceManual, OperatorId: 1,
	})
	require.ErrorIs(t, err, ErrTopUpStatusInvalid)
}

func TestRound7P1_06_ReconcileOrphanMergesSiblingReviewsForOrderCap(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &PaymentOrder{}, &PaymentOrphanEvent{})
	q100 := int64(100 * common.QuotaPerUnit)
	q30 := int64(30 * common.QuotaPerUnit)
	ext := &PaymentOrder{
		TradeNo: "R7_ORD_SIB", UserId: 72, Provider: PaymentProviderAdtyEpay, Method: "alipay",
		FaceUSD: decimal.NewFromInt(100), CreditQuota: q100, RefundQuota: q30, Status: common.TopUpStatusSuccess,
	}
	require.NoError(t, db.Create(ext).Error)

	rev1ID := (int64(10) << 12) | 1
	rev2ID := (int64(11) << 12) | 1
	o1 := &PaymentOrphanEvent{
		ID: 10, EventID: "reversal:1", EventType: "refund.succeeded", Provider: PaymentProviderAdtyEpay,
		ReferenceID: "R7_ORD_SIB", Status: PaymentOrphanStatusRefunded, ReviewID: rev1ID,
		Reviews: AdtyJSONSlice[paymentOrphanReviewStored]{
			{ID: rev1ID, Status: PaymentOrphanStatusRefunded, ExternalAmount: decimal.NewFromInt(30), ExternalCurrency: "USD"},
		},
	}
	o2 := &PaymentOrphanEvent{
		ID: 11, EventID: "reversal:2", EventType: "refund.succeeded", Provider: PaymentProviderAdtyEpay,
		ReferenceID: "R7_ORD_SIB", Status: PaymentOrphanStatusPendingReview, ReviewID: rev2ID,
		Reviews: AdtyJSONSlice[paymentOrphanReviewStored]{
			{ID: rev2ID, Status: PaymentOrphanStatusPendingReview, ExternalAmount: decimal.NewFromInt(30), ExternalCurrency: "USD"},
		},
	}
	require.NoError(t, db.Create(o1).Error)
	require.NoError(t, db.Create(o2).Error)

	// Both siblings were reviewed at $30 cumulative and $30 is already refunded, so remaining order-wide cap MUST be 0 (rejected).
	_, err := adtyValidateReconcileOrphanTx(db, ext, nil, "", o2.ID, q30)
	require.Error(t, err, "duplicate sibling reversal reviewed at $30 must not fall back to $100 face")
}
