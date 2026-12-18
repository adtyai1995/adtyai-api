package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R10_01_LegacyZeroPrincipalAndFailedTaskDoNotBlockInviterDeletion(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.BillingOperation{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.Task{},
	)

	const (
		siteID    = 10101
		inviterID = 10111
		inviteeID = 10112
	)
	now := time.Now().Unix()
	legacySnap := func() model.AdtyJSONObject[model.SiteInviteFundingSnapshot] {
		return model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{
			Data: &model.SiteInviteFundingSnapshot{
				Version:       model.SiteInviteFundingLegacy,
				Reason:        "pre_cutover",
				TermsCaptured: true,
				Eligible:      true,
				InviterID:     inviterID,
				Rate:          decimal.RequireFromString("0.1"),
			},
		}
	}

	// 1. Pre-cutover zero-principal settled request (e.g. 100% voucher/bonus):
	// finalizeAdtySiteInviteFundingTx marks snapshot.Posted = true.
	opZero := model.BillingOperation{
		OperationKey:      "req:r10-legacy-zero-principal",
		Kind:              "request",
		UserId:            inviteeID,
		SiteId:            siteID,
		State:             model.BillingSettled,
		SiteInviteFunding: legacySnap(),
	}
	require.NoError(t, db.Create(&opZero).Error)
	require.NoError(t, finalizeAdtySiteInviteFundingTx(db, &opZero))

	var reloadedZero model.BillingOperation
	require.NoError(t, db.Where("operation_key = ?", opZero.OperationKey).First(&reloadedZero).Error)
	require.NotNil(t, reloadedZero.SiteInviteFunding.Data)
	assert.True(t, reloadedZero.SiteInviteFunding.Data.Posted, "legacy zero-principal settled request must mark posted=true")

	// 2. Pre-cutover failed task with a child refund op:
	// finalizeAdtySiteInviteFundingTx marks root snapshot.Posted = true.
	failedTask := model.Task{
		ID:     10150,
		UserId: inviteeID,
		Status: model.TaskStatusFailure,
	}
	require.NoError(t, db.Create(&failedTask).Error)
	opTaskRoot := model.BillingOperation{
		OperationKey:         "req:r10-legacy-failed-task",
		Kind:                 "request",
		UserId:               inviteeID,
		SiteId:               siteID,
		State:                model.BillingSettled,
		TaskDeliveryRequired: true,
		ReferenceId:          failedTask.ID,
		SiteInviteFunding:    legacySnap(),
	}
	require.NoError(t, db.Create(&opTaskRoot).Error)
	opTaskChild := model.BillingOperation{
		OperationKey:   "task:r10-legacy-failed-task-refund",
		EarningRootKey: opTaskRoot.OperationKey,
		Kind:           "task",
		UserId:         inviteeID,
		SiteId:         siteID,
		State:          model.BillingSettled,
		ReferenceId:    failedTask.ID,
	}
	require.NoError(t, db.Create(&opTaskChild).Error)
	require.NoError(t, finalizeAdtySiteInviteFundingTx(db, &opTaskChild))

	var reloadedTaskRoot model.BillingOperation
	require.NoError(t, db.Where("operation_key = ?", opTaskRoot.OperationKey).First(&reloadedTaskRoot).Error)
	require.NotNil(t, reloadedTaskRoot.SiteInviteFunding.Data)
	assert.True(t, reloadedTaskRoot.SiteInviteFunding.Data.Posted, "legacy failed task refund must mark root posted=true")

	// 3. Historical legacy settled rows that were never marked posted=true (zero-principal request
	// and terminal failed task with no unsettled consume event) must NOT block inviter deletion.
	opHistZero := model.BillingOperation{
		OperationKey:      "req:r10-hist-legacy-zero",
		Kind:              "request",
		UserId:            inviteeID,
		SiteId:            siteID,
		State:             model.BillingSettled,
		SiteInviteFunding: legacySnap(),
	}
	require.NoError(t, db.Create(&opHistZero).Error)
	opHistFailedTask := model.BillingOperation{
		OperationKey:         "req:r10-hist-legacy-failed",
		Kind:                 "request",
		UserId:               inviteeID,
		SiteId:               siteID,
		State:                model.BillingSettled,
		TaskDeliveryRequired: true,
		ReferenceId:          failedTask.ID,
		SiteInviteFunding:    legacySnap(),
	}
	require.NoError(t, db.Create(&opHistFailedTask).Error)

	blocked, err := model.HasPendingSiteInviteFundingForInviterTx(db, inviterID)
	require.NoError(t, err)
	assert.False(t, blocked, "historical legacy zero-principal and terminal failed tasks must not block inviter deletion")

	// 4. An unsettled consume principal event on a settled legacy op MUST still block deletion.
	ev := model.AdtyOperatingPrincipalEvent{
		SiteId:       siteID,
		UserId:       inviteeID,
		EventType:    model.AdtyPrincipalEventTypeConsume,
		Direction:    "spend",
		OperationKey: opHistZero.OperationKey,
		Quota:        500,
		AmountUSD:    decimal.NewFromInt(1),
		Settled:      false,
		CreatedAt:    now,
	}
	require.NoError(t, db.Create(&ev).Error)
	blocked, err = model.HasPendingSiteInviteFundingForInviterTx(db, inviterID)
	require.NoError(t, err)
	assert.True(t, blocked, "unsettled consume principal event must still block inviter deletion")
	sites, err := model.PendingSiteInviteFundingSitesTx(db, inviterID)
	require.NoError(t, err)
	assert.Equal(t, []int{siteID}, sites)

	// Mark event settled -> deletion unblocks again.
	require.NoError(t, db.Model(&ev).Update("settled", true).Error)
	blocked, err = model.HasPendingSiteInviteFundingForInviterTx(db, inviterID)
	require.NoError(t, err)
	assert.False(t, blocked)

	// 5. A non-terminal or billing-pending task on a settled legacy op MUST still block deletion.
	pendingTask := model.Task{
		ID:     10151,
		UserId: inviteeID,
		Status: model.TaskStatusInProgress,
	}
	require.NoError(t, db.Create(&pendingTask).Error)
	opInFlightTask := model.BillingOperation{
		OperationKey:         "req:r10-legacy-inflight-task",
		Kind:                 "request",
		UserId:               inviteeID,
		SiteId:               siteID,
		State:                model.BillingSettled,
		TaskDeliveryRequired: true,
		ReferenceId:          pendingTask.ID,
		SiteInviteFunding:    legacySnap(),
	}
	require.NoError(t, db.Create(&opInFlightTask).Error)
	blocked, err = model.HasPendingSiteInviteFundingForInviterTx(db, inviterID)
	require.NoError(t, err)
	assert.True(t, blocked, "in-progress legacy task must still block inviter deletion")

	// 6. A terminal task with a billing review reason MUST still block deletion until resolved.
	require.NoError(t, db.Model(&pendingTask).Updates(map[string]any{
		"status":       model.TaskStatusSuccess,
		"private_data": model.TaskPrivateData{BillingReviewReason: "missing_adaptor"},
	}).Error)
	blocked, err = model.HasPendingSiteInviteFundingForInviterTx(db, inviterID)
	require.NoError(t, err)
	assert.True(t, blocked, "review-flagged terminal legacy task must still block inviter deletion")

	// Clear review reason -> deletion unblocks again.
	require.NoError(t, db.Model(&pendingTask).Updates(map[string]any{
		"status":       model.TaskStatusFailure,
		"private_data": model.TaskPrivateData{},
	}).Error)
	blocked, err = model.HasPendingSiteInviteFundingForInviterTx(db, inviterID)
	require.NoError(t, err)
	assert.False(t, blocked)

	// 7. A reserved (not-yet-settled) legacy op MUST still block deletion.
	opReserved := model.BillingOperation{
		OperationKey:      "req:r10-legacy-reserved",
		Kind:              "request",
		UserId:            inviteeID,
		SiteId:            siteID,
		State:             model.BillingReserved,
		SiteInviteFunding: legacySnap(),
	}
	require.NoError(t, db.Create(&opReserved).Error)
	blocked, err = model.HasPendingSiteInviteFundingForInviterTx(db, inviterID)
	require.NoError(t, err)
	assert.True(t, blocked, "reserved legacy operation must still block inviter deletion")
}
