package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Reverse the settled lot through the billing model so a regression dropping
// the link between a returned share and its original spend is observable here.
func TestReferralRefundUsesOriginalConsumption(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			require.NoError(t, r.db.AutoMigrate(&model.PaymentOrder{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}))
			now := time.Now().Unix()
			unit := common.QuotaPerUnitDecimal().IntPart()
			order := model.PaymentOrder{TradeNo: "paid", UserId: 12, SiteId: site, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup}
			require.NoError(t, r.db.Create(&order).Error)
			batch := model.AdtyFundBatch{UserId: 12, SiteId: &site, Kind: "principal", Source: "paid", Original: 400 * unit}
			require.NoError(t, r.db.Create(&batch).Error)
			spend := func(key string, usd int64, at int64) {
				require.NoError(t, r.db.Create(&model.AdtyFundAllocation{UserId: 12, BatchId: batch.Id, OperationId: key, Kind: "principal", Source: batch.Source, Held: usd * unit, Settled: usd * unit}).Error)
				r.event(t, key, usd, at)
			}
			refund := func(key, original string, usd int64) {
				require.NoError(t, r.db.Transaction(func(tx *gorm.DB) error {
					return model.ReverseSettledAdtyFundAllocationsTx(tx, 12, original, key, usd*unit)
				}))
			}
			net := func(want int64) {
				t.Helper()
				var credited, debts decimal.Decimal
				gross := "commission_amount + offset_applied_usd"
				if site > 0 {
					gross = "commission_amount" // subsite retains its gross even after offset
				}
				require.NoError(t, r.db.Model(&model.ReferralCommission{}).Where("invitee_user_id = 12").Select("COALESCE(SUM("+gross+"),0)").Scan(&credited).Error)
				require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debts).Error)
				require.True(t, credited.Sub(debts).Equal(decimal.NewFromInt(want)), "gross %s less reversals %s, want %d", credited, debts, want)
			}
			spend("direct:first", 100, now-7500)
			r.settle(t, now-7200)
			r.rate(t, 20)
			spend("direct:second", 100, now-4000)
			r.settle(t, now-3600)
			net(30)
			// The second charge predates per-event commission snapshots.
			require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "direct:second").Update("metadata", "").Error)
			r.rate(t, 5)
			refund("partial-1", "direct:first", 60)
			spend("direct:new", 20, now)
			r.settle(t, now+3600)
			net(25) // $30 - $6 (old 10%) + $1 (new 5%)
			refund("partial-2", "direct:first", 40)
			refund("other-rate", "direct:second", 50)
			r.settle(t, now+7200)
			r.settle(t, now+7200)
			net(11) // $25 - $4 - $10
			// One stream reconciliation returns pieces of two old rounds plus
			// a round that never qualified for commission.
			r.rate(t, 0)
			spend("direct:zero", 20, now)
			r.settle(t, now+10800)
			r.rate(t, 25)
			require.NoError(t, adtyRecordPrincipalConsumeEventsTx(r.db, 12, "combined", []model.AdtyPrincipalBatchDelta{
				{SiteId: site, Source: "paid", OriginalOperation: "direct:second", Quota: -20 * unit},
				{SiteId: site, Source: "paid", OriginalOperation: "direct:new", Quota: -20 * unit},
				{SiteId: site, Source: "paid", OriginalOperation: "direct:zero", Quota: -20 * unit},
			}))
			r.settle(t, now+14400)
			net(6) // $11 - $4 (20%) - $1 (5%) - $0
		})
	}
}

func TestPG18ExternalReversalOverlapPreservesOtherTopUpRefund(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyOperatingPrincipalEvent{}, &model.Task{}, &model.BillingOperation{}))
	// Seed the persisted external-reversal facts without requiring a new API in
	// this refund regression. The production migration will add these columns.
	for _, column := range []string{"external_attributed_quota", "external_refund_overlap_quota"} {
		if !db.Migrator().HasColumn(&model.AdtyFundAllocation{}, column) {
			require.NoError(t, db.Exec("ALTER TABLE adty_fund_allocations ADD COLUMN "+column+" bigint NOT NULL DEFAULT 0").Error)
		}
	}
	previousHook := model.AdtyAfterPrincipalDeltaTx
	model.AdtyAfterPrincipalDeltaTx = adtyRecordPrincipalConsumeEventsTx
	t.Cleanup(func() { model.AdtyAfterPrincipalDeltaTx = previousHook })
	const userID = 12
	const operation = "direct:mixed-topups"
	unit := int64(500000)
	site := 0
	require.NoError(t, db.Create(&model.User{Id: userID, Username: "reversal-refund", Status: common.UserStatusEnabled, UsedQuota: int(100 * unit)}).Error)
	token := model.Token{Id: 41, UserId: userID, Key: "reversal-refund-token", Status: common.TokenStatusEnabled, UsedQuota: int(100 * unit)}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, db.Create(&model.BillingOperation{OperationKey: operation, EarningRootKey: operation,
		UserId: userID, TokenId: token.Id, PayerKind: model.BillingPayerPersonal, Kind: "direct", State: model.BillingSettled, AppliedQuota: int(100 * unit), TokenAppliedQuota: int(100 * unit)}).Error)
	task := model.Task{UserId: userID, TaskID: "reversal-refund-task", Status: model.TaskStatusSuccess, Quota: int(100 * unit),
		PrivateData: model.TaskPrivateData{BillingOperationKey: operation, TokenId: token.Id}}
	require.NoError(t, db.Create(&task).Error)
	for _, trade := range []string{"topup-b", "topup-a"} {
		require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: trade, UserId: userID, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup}).Error)
	}
	batchB := model.AdtyFundBatch{UserId: userID, SiteId: &site, Kind: "principal", Source: "topup-b", Original: 60 * unit}
	batchA := model.AdtyFundBatch{UserId: userID, SiteId: &site, Kind: "principal", Source: "topup-a", Original: 40 * unit}
	require.NoError(t, db.Create(&batchB).Error)
	require.NoError(t, db.Create(&batchA).Error)
	allocationB := model.AdtyFundAllocation{UserId: userID, BatchId: batchB.Id, OperationId: operation, Kind: "principal", Source: batchB.Source, Held: 60 * unit, Settled: 60 * unit}
	allocationA := model.AdtyFundAllocation{UserId: userID, BatchId: batchA.Id, OperationId: operation, Kind: "principal", Source: batchA.Source, Held: 40 * unit, Settled: 40 * unit}
	require.NoError(t, db.Create(&allocationB).Error)
	require.NoError(t, db.Create(&allocationA).Error)
	require.NoError(t, db.Model(&allocationA).Update("external_attributed_quota", 40*unit).Error)
	refund := func(target int64) string {
		t.Helper()
		require.NoError(t, db.First(&task, task.ID).Error)
		key, err := model.QueueTaskBillingOperation(&task, int(target), false)
		require.NoError(t, err)
		type result struct {
			applied bool
			err     error
		}
		results := make(chan result, 2)
		start := make(chan struct{})
		for range 2 {
			go func() {
				<-start
				_, applied, settleErr := model.ApplyBillingSettlement(key)
				results <- result{applied: applied, err: settleErr}
			}()
		}
		close(start)
		appliedCount := 0
		for range 2 {
			outcome := <-results
			require.NoError(t, outcome.err)
			if outcome.applied {
				appliedCount++
			}
		}
		assert.Equal(t, 1, appliedCount, "concurrent settlement must restore and match a share exactly once")
		_, applied, err := model.ApplyBillingSettlement(key)
		require.NoError(t, err)
		assert.False(t, applied, "replay must not restore funds or match external attribution twice")
		return key
	}
	firstKey := refund(80 * unit)
	var count int64
	require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", firstKey).Count(&count).Error)
	assert.Zero(t, count, "A's previously accounted external reversal must not create another commission refund")
	secondKey := refund(30 * unit)
	var event model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.Where("operation_key = ? AND event_type = ?", secondKey, model.AdtyPrincipalEventTypeConsume).Take(&event).Error)
	assert.Equal(t, -30*unit, event.Quota, "only B's 30 USD creates a new commission reversal")
	assert.True(t, event.AmountUSD.Equal(decimal.NewFromInt(-30)))
	var sources referralRefundSources
	require.NoError(t, common.UnmarshalJsonStr(event.Metadata, &sources))
	assert.Equal(t, map[string]int64{operation: 30 * unit}, sources.Sources)
	require.NoError(t, db.First(&batchA, batchA.Id).Error)
	require.NoError(t, db.First(&batchB, batchB.Id).Error)
	assert.Equal(t, 40*unit, batchA.Remaining, "the actual refund still restores all of A")
	assert.Equal(t, 30*unit, batchB.Remaining, "the actual refund still restores B independently")
	var matched int64
	require.NoError(t, db.Model(&model.AdtyFundAllocation{}).Where("id = ?", allocationA.Id).Select("external_refund_overlap_quota").Scan(&matched).Error)
	assert.Equal(t, 40*unit, matched)
	var user model.User
	require.NoError(t, db.First(&user, userID).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, int(70*unit), user.Quota, "real task refunds restore the full original payer amount")
	assert.Equal(t, int(30*unit), user.UsedQuota)
	assert.Equal(t, int(70*unit), token.RemainQuota)
	assert.Equal(t, int(30*unit), token.UsedQuota)
}

func TestPG18ReferralPostingPreservesExternalReversalBasis(t *testing.T) {
	for _, site := range []int{0, 22} {
		for _, rate := range []int64{0, 10} {
			t.Run(fmt.Sprintf("site%d/rate%d", site, rate), func(t *testing.T) {
				r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
				r.rate(t, rate)
				now := time.Now().Unix()
				r.event(t, "direct:externally-reversed", 100, now-7200)
				require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).
					Where("operation_key = ?", "direct:externally-reversed").
					Update("metadata", `{"quota":50000000,"external_reversed":20000000}`).Error)
				r.settle(t, now-3600)
				r.settle(t, now-3600)
				r.assertCommissions(t, rate*6/10)
				var event model.AdtyOperatingPrincipalEvent
				require.NoError(t, r.db.Where("operation_key = ?", "direct:externally-reversed").Take(&event).Error)
				assert.Equal(t, int64(50_000_000), event.Quota, "the original payment consumption remains immutable")
				assert.True(t, event.AmountUSD.Equal(decimal.NewFromInt(100)))
				var stored struct {
					Quota            int64 `json:"quota"`
					ExternalReversed int64 `json:"external_reversed"`
					ExternalAbsorbed int64 `json:"external_absorbed"`
					Returned         int64 `json:"returned"`
				}
				require.NoError(t, common.UnmarshalJsonStr(event.Metadata, &stored))
				assert.Equal(t, int64(30_000_000), stored.Quota)
				assert.Equal(t, int64(20_000_000), stored.ExternalReversed, "posting must preserve the independent external fact")
				assert.Equal(t, stored.ExternalReversed, stored.ExternalAbsorbed, "the initial commission already excludes this amount")
				assert.Zero(t, stored.Returned, "a provider reversal is not an actual task refund")
			})
		}
	}
}

func TestPG18ApplyExternalReversalForActorReclaimsOnlyOriginalTopUpAndReplaysEvidence(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}))
	unit := int64(500_000)
	root := model.User{Username: "external-reversal-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	customer := model.User{Username: "external-reversal-customer", Status: common.UserStatusEnabled, Quota: int(100 * unit)}
	require.NoError(t, db.Create(&customer).Error)
	order := model.PaymentOrder{TradeNo: "external-reversal-service-original", UserId: customer.Id,
		Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD",
		ProviderMerchantId: "merchant-snapshot"}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, customer.Id, model.AdtyFundBatchSiteID(0), order.TradeNo, order.CreditQuota, 0))
	input := model.AdtyExternalReversalInput{TradeNo: order.TradeNo, ExternalEventID: "evt-cumulative-50",
		CumulativeExternalAmount: "50", ExternalCurrency: "USD", Proof: "verified provider evidence",
		Reason: "verified external reversal", IdempotencyKey: "external-reversal-50",
		Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: common.RoleRootUser}}
	require.NoError(t, db.Exec("ALTER TABLE audit_intents ADD CONSTRAINT reject_reversal_audit CHECK (false)").Error)
	failed, err := ApplyAdtyExternalReversalForActor(input)
	require.ErrorContains(t, err, "reject_reversal_audit")
	require.Nil(t, failed)
	var rolledBackCustomer model.User
	require.NoError(t, db.First(&rolledBackCustomer, customer.Id).Error)
	require.Equal(t, int(100*unit), rolledBackCustomer.Quota)
	var rolledBackBatch model.AdtyFundBatch
	require.NoError(t, db.Where("source = ?", order.TradeNo).Take(&rolledBackBatch).Error)
	require.EqualValues(t, 100*unit, rolledBackBatch.Remaining)
	var count int64
	require.NoError(t, db.Model(&model.AdtyFinancialAdjustment{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Model(&model.AdtyBalanceLedger{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Exec("ALTER TABLE audit_intents DROP CONSTRAINT reject_reversal_audit").Error)

	type launchResult struct {
		adjustment *model.AdtyFinancialAdjustment
		err        error
	}
	start := make(chan struct{})
	results := make(chan launchResult, 2)
	for _, key := range []string{input.IdempotencyKey, "external-reversal-concurrent-alias"} {
		go func() {
			request := input
			request.IdempotencyKey = key
			<-start
			saved, err := ApplyAdtyExternalReversalForActor(request)
			results <- launchResult{saved, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	result := first.adjustment
	require.Equal(t, result.Id, second.adjustment.Id)
	require.NotNil(t, result)
	require.NotNil(t, result.ReversalDetails.Data)
	assert.EqualValues(t, 50*unit, result.DeltaQuota*-1)
	assert.EqualValues(t, 50*unit, result.ReversalDetails.Data.CumulativePrincipalQuota)
	assert.EqualValues(t, 50*unit, result.ReversalDetails.Data.ReclaimedPrincipalQuota)
	assert.Zero(t, result.ReversalDetails.Data.UnrecoveredQuota)
	var updatedCustomer model.User
	require.NoError(t, db.First(&updatedCustomer, customer.Id).Error)
	assert.Equal(t, int(50*unit), updatedCustomer.Quota)
	var updatedBatch model.AdtyFundBatch
	require.NoError(t, db.Where("user_id = ? AND source = ? AND kind = ?", customer.Id, order.TradeNo, model.AdtyFundBatchKindPrincipal).Take(&updatedBatch).Error)
	assert.EqualValues(t, 50*unit, updatedBatch.Remaining)
	var unchangedOrder model.PaymentOrder
	require.NoError(t, db.First(&unchangedOrder, order.Id).Error)
	assert.Equal(t, common.TopUpStatusSuccess, unchangedOrder.Status, "external reconciliation must not revive the retired customer refund flow")
	assert.Zero(t, unchangedOrder.RefundQuota)
	var auditCount int64
	require.NoError(t, db.Model(&model.AuditIntent{}).Count(&auditCount).Error)
	assert.EqualValues(t, 1, auditCount)
	var intent model.AuditIntent
	require.NoError(t, db.First(&intent).Error)
	assert.NotContains(t, intent.Payload, input.Proof)
	var adjustmentCount int64
	require.NoError(t, db.Model(&model.AdtyFinancialAdjustment{}).Where("order_ref = ? AND funding_source = ?", order.TradeNo, model.AdtyAdjustSourceExternalReversal).Count(&adjustmentCount).Error)
	assert.EqualValues(t, 1, adjustmentCount)
	input.IdempotencyKey = "external-reversal-alias-key"
	replayed, err := ApplyAdtyExternalReversalForActor(input)
	require.NoError(t, err)
	assert.Equal(t, result.Id, replayed.Id, "the external evidence identity de-duplicates aliases even when the idempotency key changes")
	require.NoError(t, db.Model(&model.AdtyFinancialAdjustment{}).Where("order_ref = ? AND funding_source = ?", order.TradeNo, model.AdtyAdjustSourceExternalReversal).Count(&adjustmentCount).Error)
	assert.EqualValues(t, 1, adjustmentCount)
}

func TestPG18ApplyExternalReversalForActorUnresolvedTracksDoNotSuppressActualRefund(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}, &model.AdtyOperatingPrincipalEvent{}, &model.BillingOperation{}))
	const unit int64 = 500_000
	root := model.User{Username: "unresolved-external-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "unresolved-external-customer", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&customer).Error)
	order := model.PaymentOrder{TradeNo: "unresolved-external-original", UserId: customer.Id,
		Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
	require.NoError(t, db.Create(&order).Error)
	batch := model.AdtyFundBatch{UserId: customer.Id, SiteId: model.AdtyFundBatchSiteID(0), Kind: model.AdtyFundBatchKindPrincipal,
		Source: order.TradeNo, Original: 100 * unit}
	require.NoError(t, db.Create(&batch).Error)
	allocation := model.AdtyFundAllocation{UserId: customer.Id, BatchId: batch.Id, OperationId: "direct:unresolved-external",
		Kind: batch.Kind, Source: batch.Source, Held: 100 * unit, Settled: 100 * unit}
	require.NoError(t, db.Create(&allocation).Error)
	input := model.AdtyExternalReversalInput{TradeNo: order.TradeNo, ExternalEventID: "unresolved-40", CumulativeExternalAmount: "40",
		ExternalCurrency: "USD", Proof: "verified original external evidence", Reason: "original consumption evidence incomplete",
		IdempotencyKey: "unresolved-40", Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: common.RoleRootUser}}
	result, err := ApplyAdtyExternalReversalForActor(input)
	require.NoError(t, err)
	require.NotNil(t, result.ReversalDetails.Data)
	assert.EqualValues(t, 40*unit, result.ReversalDetails.Data.ConsumedQuota)
	assert.True(t, result.ReversalDetails.Data.NeedsReview)
	assert.Zero(t, result.DeltaQuota, "adjustment delta records actual wallet movement, not unrecovered responsibility")
	var persisted model.AdtyFinancialAdjustment
	require.NoError(t, db.First(&persisted, result.Id).Error)
	assert.Zero(t, persisted.DeltaQuota)
	require.NoError(t, db.First(&allocation, allocation.Id).Error)
	assert.Zero(t, allocation.ExternalAttributedQuota, "missing revenue evidence cannot commit a refund-overlap exclusion")
	oldHook := model.AdtyAfterPrincipalDeltaTx
	model.AdtyAfterPrincipalDeltaTx = adtyRecordPrincipalConsumeEventsTx
	t.Cleanup(func() { model.AdtyAfterPrincipalDeltaTx = oldHook })
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.ReverseSettledAdtyFundAllocationsTx(tx, customer.Id, allocation.OperationId, "task:unresolved-refund", 20*unit)
	}))
	var refund model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.Where("operation_key = ? AND event_type = ?", "task:unresolved-refund", model.AdtyPrincipalEventTypeConsume).Take(&refund).Error)
	assert.EqualValues(t, -20*unit, refund.Quota, "the actual refund must retain its complete original revenue reversal")
}

func TestPG18ApplyExternalReversalClassifiesOriginalPrincipal(t *testing.T) {
	for _, teamOrder := range []bool{false, true} {
		t.Run(fmt.Sprintf("team=%t", teamOrder), func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}))
			const unit int64 = 500_000
			root := model.User{Username: "classify-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
			customer := model.User{Username: "classify-customer", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&root).Error)
			require.NoError(t, db.Create(&customer).Error)

			order := model.PaymentOrder{TradeNo: "external-classification", UserId: customer.Id,
				Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
				FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
			batch := model.AdtyFundBatch{UserId: customer.Id, SiteId: model.AdtyFundBatchSiteID(0),
				OwnerType: model.AdtyBalanceOwnerUser, OwnerId: int64(customer.Id), Kind: model.AdtyFundBatchKindPrincipal,
				Source: order.TradeNo, Original: order.CreditQuota, Remaining: 30 * unit}
			settled := 20 * unit
			if teamOrder {
				team := model.AdtyTeam{LeaderUserId: customer.Id, Name: "classification", Status: model.AdtyTeamStatusActive, SharedQuota: 15 * unit}
				require.NoError(t, db.Create(&team).Error)
				order.TeamId, order.Business = team.Id, model.AdtyBusinessTeamTopup
				batch.UserId, batch.OwnerType, batch.OwnerId, batch.Kind = 0, model.AdtyBalanceOwnerTeam, team.Id, "topup"
				batch.Remaining, settled = 15*unit, 0
			} else {
				require.NoError(t, db.Model(&customer).Update("quota", 30*unit).Error)
			}
			require.NoError(t, db.Create(&order).Error)
			require.NoError(t, db.Create(&batch).Error)
			spent := model.AdtyFundAllocation{OwnerType: batch.OwnerType, OwnerId: batch.OwnerId, UserId: batch.UserId,
				BatchId: batch.Id, OperationId: "classified-spend", Kind: batch.Kind, Source: batch.Source,
				Held: 20 * unit, Settled: settled}
			reserved := model.AdtyFundAllocation{OwnerType: batch.OwnerType, OwnerId: batch.OwnerId, UserId: batch.UserId,
				BatchId: batch.Id, OperationId: "classified-reservation", Kind: batch.Kind, Source: batch.Source,
				Held: 15 * unit, Reserved: teamOrder}
			require.NoError(t, db.Create(&[]model.AdtyFundAllocation{spent, reserved}).Error)

			result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
				TradeNo: order.TradeNo, ExternalEventID: "classification-100", CumulativeExternalAmount: "100",
				ExternalCurrency: "USD", Proof: "verified", Reason: "reconcile original payment", IdempotencyKey: "classification-100",
				Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: common.RoleRootUser},
			})
			require.NoError(t, err)
			require.NotNil(t, result.ReversalDetails.Data)
			facts := result.ReversalDetails.Data
			assert.EqualValues(t, 15*unit, facts.ReclaimedPrincipalQuota)
			assert.EqualValues(t, 20*unit, facts.ConsumedQuota)
			assert.EqualValues(t, 15*unit, facts.InFlightQuota)
			assert.EqualValues(t, 50*unit, facts.UnattributedQuota)
			assert.EqualValues(t, -15*unit, result.DeltaQuota)
			assert.EqualValues(t, 85*unit, facts.UnrecoveredPrincipalQuota)
		})
	}
}

func TestPG18ApplyExternalReversalExpiresGiftBeforeReclaim(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}))
	const unit int64 = 500_000
	root := model.User{Username: "expired-gift-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "expired-gift-customer", Status: common.UserStatusEnabled, Quota: int(17 * unit)}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&customer).Error)
	order := model.PaymentOrder{TradeNo: "external-expired-gift", UserId: customer.Id,
		Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(10), BonusUSD: decimal.NewFromInt(10), CreditQuota: 20 * unit,
		PaidAmount: decimal.NewFromInt(10), PaidCurrency: "USD"}
	require.NoError(t, db.Create(&order).Error)
	expires := time.Now().Add(-time.Hour).Unix()
	gift := model.AdtyFundBatch{UserId: customer.Id, SiteId: model.AdtyFundBatchSiteID(0), Kind: model.AdtyFundBatchKindExpiringBonus,
		Source: order.TradeNo, Original: 10 * unit, Remaining: 10 * unit, ExpiresAt: &expires}
	other := model.AdtyFundBatch{UserId: customer.Id, SiteId: model.AdtyFundBatchSiteID(0), Kind: model.AdtyFundBatchKindPrincipal,
		Source: "untouched-other-payment", Original: 7 * unit, Remaining: 7 * unit}
	require.NoError(t, db.Create(&gift).Error)
	require.NoError(t, db.Create(&other).Error)
	result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo: order.TradeNo, ExternalEventID: "expired-10", CumulativeExternalAmount: "10",
		ExternalCurrency: "USD", Proof: "verified", Reason: "reconcile original payment", IdempotencyKey: "expired-10",
		Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: common.RoleRootUser},
	})
	require.NoError(t, err)
	require.NotNil(t, result.ReversalDetails.Data)
	assert.Zero(t, result.DeltaQuota)
	assert.Zero(t, result.ReversalDetails.Data.ReclaimedBonusQuota)
	assert.EqualValues(t, 7*unit, result.BalanceBefore)
	assert.EqualValues(t, 7*unit, result.BalanceAfter)
	require.NoError(t, db.First(&gift, gift.Id).Error)
	assert.Equal(t, model.AdtyFundBatchStatusExpired, gift.Status)
	assert.EqualValues(t, 10*unit, gift.ExpiredQuota)
	require.NoError(t, db.First(&other, other.Id).Error)
	assert.EqualValues(t, 7*unit, other.Remaining)
	require.NoError(t, db.First(&customer, customer.Id).Error)
	assert.EqualValues(t, 7*unit, customer.Quota)
	var ledger model.AdtyBalanceLedger
	require.NoError(t, db.Where("user_id = ? AND type = ?", customer.Id, model.AdtyLedgerTypeGiftExpire).Take(&ledger).Error)
	assert.EqualValues(t, -10*unit, ledger.DeltaQuota)
}

func TestPG18ApplyExternalReversalReclaimsAvailableGiftWhenPrincipalWasConsumed(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}))
	const unit int64 = 500_000
	root := model.User{Username: "external-gift-only-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "external-gift-only-customer", Status: common.UserStatusEnabled, Quota: int(100 * unit)}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&customer).Error)
	order := model.PaymentOrder{TradeNo: "external-gift-only-source", UserId: customer.Id,
		Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), BonusUSD: decimal.NewFromInt(100), CreditQuota: 200 * unit,
		PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
	require.NoError(t, db.Create(&order).Error)
	principal := model.AdtyFundBatch{UserId: customer.Id, SiteId: model.AdtyFundBatchSiteID(0),
		OwnerType: model.AdtyBalanceOwnerUser, OwnerId: int64(customer.Id), Kind: model.AdtyFundBatchKindPrincipal,
		Source: order.TradeNo, Original: 100 * unit}
	bonus := model.AdtyFundBatch{UserId: customer.Id, SiteId: model.AdtyFundBatchSiteID(0),
		OwnerType: model.AdtyBalanceOwnerUser, OwnerId: int64(customer.Id), Kind: model.AdtyFundBatchKindBonus,
		Source: order.TradeNo, Original: 100 * unit, Remaining: 100 * unit}
	require.NoError(t, db.Create(&principal).Error)
	require.NoError(t, db.Create(&bonus).Error)
	require.NoError(t, db.Create(&model.AdtyFundAllocation{OwnerType: principal.OwnerType, OwnerId: principal.OwnerId,
		UserId: customer.Id, BatchId: principal.Id, OperationId: "direct:consumed-principal", Kind: principal.Kind,
		Source: order.TradeNo, Held: 100 * unit, Settled: 100 * unit}).Error)

	result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo: order.TradeNo, ExternalEventID: "external-gift-only-full", CumulativeExternalAmount: "100",
		ExternalCurrency: "USD", Proof: "verified provider evidence", Reason: "reconcile original payment",
		IdempotencyKey: "external-gift-only-full", Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: common.RoleRootUser},
	})
	require.NoError(t, err)
	require.NotNil(t, result.ReversalDetails.Data)
	assert.EqualValues(t, 100*unit, result.ReversalDetails.Data.ReclaimedBonusQuota,
		"the available amount belongs to the original gift lot and must not be lost behind the consumed principal target")
	assert.EqualValues(t, 100*unit, result.ReversalDetails.Data.UnrecoveredPrincipalQuota,
		"reclaiming the original gift must not classify it as recovered principal")
	assert.EqualValues(t, 100*unit, -result.DeltaQuota)
	assert.EqualValues(t, 100*unit, result.ReversalDetails.Data.ConsumedQuota)
	require.NoError(t, db.First(&customer, customer.Id).Error)
	assert.Zero(t, customer.Quota)
	require.NoError(t, db.First(&bonus, bonus.Id).Error)
	assert.Zero(t, bonus.Remaining)
	require.NoError(t, db.First(&principal, principal.Id).Error)
	assert.Zero(t, principal.Remaining)
}

func TestPG18ApplyExternalReversalClawsBackOriginalMainReferral(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	require.NoError(t, db.AutoMigrate(&model.PaymentOrder{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.AdtyFinancialAdjustment{}))
	root := model.User{Username: "external-main-reversal-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	const unit int64 = 500000
	order := model.PaymentOrder{TradeNo: "external-main-referral-order", UserId: 12, Status: common.TopUpStatusSuccess,
		Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup, FaceUSD: decimal.NewFromInt(100),
		CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
	require.NoError(t, db.Create(&order).Error)
	batch := model.AdtyFundBatch{UserId: 12, OwnerType: model.AdtyBalanceOwnerUser, OwnerId: 12,
		SiteId: model.AdtyFundBatchSiteID(0), Kind: model.AdtyFundBatchKindPrincipal, Source: order.TradeNo,
		Original: 100 * unit, Remaining: 0}
	require.NoError(t, db.Create(&batch).Error)
	require.NoError(t, db.Create(&model.AdtyFundAllocation{OwnerType: model.AdtyBalanceOwnerUser, OwnerId: 12, UserId: 12,
		BatchId: batch.Id, OperationId: "direct:external-main-referral", Kind: batch.Kind, Source: batch.Source,
		Held: 100 * unit, Settled: 100 * unit}).Error)
	at := time.Now().Truncate(time.Hour).Unix()
	r.event(t, "direct:external-main-referral", 100, at-7200)
	r.settle(t, at-3600)
	var commission model.ReferralCommission
	require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&commission).Error)
	require.Equal(t, "10", commission.CommissionAmount.String())
	result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo: order.TradeNo, ExternalEventID: "external-main-referral-100", CumulativeExternalAmount: "100",
		ExternalCurrency: "USD", Proof: "verified", Reason: "provider reversal", IdempotencyKey: "external-main-referral-100",
		Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: common.RoleRootUser},
	})
	require.NoError(t, err)
	require.NotNil(t, result.ReversalDetails.Data)
	assert.Equal(t, "10", result.ReversalDetails.Data.MainReferral.ResponsibleUSD.String())
	require.NoError(t, db.First(&commission, commission.Id).Error)
	assert.Equal(t, "0", commission.CommissionAmount.String())
}

func TestPG18ApplyExternalReversalAndActualTaskRefundShareOriginalAllowance(t *testing.T) {
	for _, providerFirst := range []bool{false, true} {
		for _, posted := range []bool{false, true} {
			t.Run(fmt.Sprintf("providerFirst=%t/posted=%t", providerFirst, posted), func(t *testing.T) {
				db := openIsolatedServicePG18DB(t)
				r := seedReferralConsumeFixture(t, db, 0)
				require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}))
				const unit int64 = 500_000
				const operation = "direct:aggregate-real-refund"
				root := model.User{Id: 14, Username: "aggregate-real-refund-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
				require.NoError(t, db.Create(&root).Error)
				require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).Update("used_quota", 100*unit).Error)
				order := model.PaymentOrder{TradeNo: "aggregate-real-refund-order", UserId: 12,
					Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
					FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
				require.NoError(t, db.Create(&order).Error)
				batch := model.AdtyFundBatch{UserId: 12, SiteId: model.AdtyFundBatchSiteID(0), Kind: model.AdtyFundBatchKindPrincipal,
					Source: order.TradeNo, Original: 100 * unit}
				require.NoError(t, db.Create(&batch).Error)
				allocation := model.AdtyFundAllocation{UserId: 12, BatchId: batch.Id, OperationId: operation,
					Kind: batch.Kind, Source: batch.Source, Held: 100 * unit, Settled: 100 * unit}
				require.NoError(t, db.Create(&allocation).Error)
				token := model.Token{Id: 41, UserId: 12, Key: "aggregate-real-refund-token", Status: common.TokenStatusEnabled, UsedQuota: int(100 * unit)}
				require.NoError(t, db.Create(&token).Error)
				require.NoError(t, db.Create(&model.BillingOperation{OperationKey: operation, EarningRootKey: operation,
					UserId: 12, TokenId: token.Id, PayerKind: model.BillingPayerPersonal, Kind: "direct", State: model.BillingSettled,
					AppliedQuota: int(100 * unit), TokenAppliedQuota: int(100 * unit)}).Error)
				task := model.Task{UserId: 12, TaskID: "aggregate-real-refund-task", Status: model.TaskStatusSuccess, Quota: int(100 * unit),
					PrivateData: model.TaskPrivateData{BillingOperationKey: operation, TokenId: token.Id}}
				require.NoError(t, db.Create(&task).Error)
				previousHook := model.AdtyAfterPrincipalDeltaTx
				model.AdtyAfterPrincipalDeltaTx = adtyRecordPrincipalConsumeEventsTx
				t.Cleanup(func() { model.AdtyAfterPrincipalDeltaTx = previousHook })
				at := time.Now().Truncate(time.Hour).Unix()
				r.event(t, operation, 100, at-7200)
				if posted {
					r.settle(t, at-3600)
				}
				refund := func(target int64) {
					t.Helper()
					require.NoError(t, db.First(&task, task.ID).Error)
					key, err := model.QueueTaskBillingOperation(&task, int(target), false)
					require.NoError(t, err)
					_, applied, err := model.ApplyBillingSettlement(key)
					require.NoError(t, err)
					require.True(t, applied)
				}
				if !providerFirst {
					refund(60 * unit)
					r.settle(t, at+3600)
				}
				amount := "100"
				if providerFirst {
					amount = "40"
				}
				result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
					TradeNo: order.TradeNo, ExternalEventID: "aggregate-real-refund-" + amount, CumulativeExternalAmount: amount,
					ExternalCurrency: "USD", Proof: "verified provider evidence", Reason: "original source reversal",
					IdempotencyKey: "aggregate-real-refund-" + amount, Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role},
				})
				require.NoError(t, err)
				require.False(t, result.ReversalDetails.Data.MainReferral.NeedsReview)
				refund(0)
				r.settle(t, at+7200)
				r.settle(t, at+7200)
				var spend model.AdtyOperatingPrincipalEvent
				require.NoError(t, db.Where("operation_key = ? AND direction = 'spend'", operation).Take(&spend).Error)
				var basis referralSpendBasis
				require.NoError(t, common.UnmarshalJsonStr(spend.Metadata, &basis))
				if providerFirst {
					assert.EqualValues(t, 40*unit, basis.ExternalReversed)
					if posted {
						assert.EqualValues(t, 60*unit, basis.Returned)
					}
				} else {
					assert.EqualValues(t, 60*unit, basis.ExternalReversed)
					if posted {
						assert.EqualValues(t, 40*unit, basis.Returned)
					}
					assert.EqualValues(t, 40*unit, result.ReversalDetails.Data.ReclaimedPrincipalQuota)
				}
				var refundQuota int64
				require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("user_id = ? AND direction = 'refund'", 12).
					Select("COALESCE(SUM(quota), 0)").Scan(&refundQuota).Error)
				if providerFirst {
					assert.EqualValues(t, -60*unit, refundQuota)
				} else {
					assert.EqualValues(t, -40*unit, refundQuota)
				}
				var commissions []model.ReferralCommission
				require.NoError(t, db.Where("invitee_user_id = ?", 12).Find(&commissions).Error)
				if providerFirst && !posted {
					assert.Empty(t, commissions, "both causes net the initial commission to zero")
				} else {
					require.Len(t, commissions, 1)
					require.NotNil(t, commissions[0].RefundableCommissionUSD)
					assert.True(t, commissions[0].RefundableCommissionUSD.IsZero(), "the original commission has no allowance left after both causes")
				}
				require.NoError(t, db.First(&allocation, allocation.Id).Error)
				assert.Equal(t, allocation.ExternalAttributedQuota, allocation.ExternalRefundOverlapQuota)
				assert.Zero(t, allocation.Settled)
				require.NoError(t, db.First(&token, token.Id).Error)
				assert.EqualValues(t, 100*unit, token.RemainQuota)
				assert.Zero(t, token.UsedQuota)
			})
		}
	}
}

func TestPG18ApplyExternalReversalContinuesUnresolvedSourceWithNewEvidence(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}))
	const unit int64 = 500_000
	const operation = "direct:late-source-evidence"
	root := model.User{Id: 14, Username: "late-source-evidence-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	order := model.PaymentOrder{TradeNo: "late-source-evidence-order", UserId: 12,
		Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
	require.NoError(t, db.Create(&order).Error)
	batch := model.AdtyFundBatch{UserId: 12, SiteId: model.AdtyFundBatchSiteID(0), Kind: model.AdtyFundBatchKindPrincipal,
		Source: order.TradeNo, Original: 100 * unit}
	require.NoError(t, db.Create(&batch).Error)
	allocation := model.AdtyFundAllocation{UserId: 12, BatchId: batch.Id, OperationId: operation,
		Kind: batch.Kind, Source: batch.Source, Held: 100 * unit, Settled: 100 * unit}
	require.NoError(t, db.Create(&allocation).Error)
	input := model.AdtyExternalReversalInput{TradeNo: order.TradeNo, ExternalEventID: "late-evidence-first",
		CumulativeExternalAmount: "40", ExternalCurrency: "USD", Proof: "original verified provider fact",
		Reason: "original consumption accounting awaits reconciliation", IdempotencyKey: "late-evidence-first",
		Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role}}
	first, err := ApplyAdtyExternalReversalForActor(input)
	require.NoError(t, err)
	require.True(t, first.ReversalDetails.Data.MainReferral.NeedsReview)
	require.NoError(t, db.First(&allocation, allocation.Id).Error)
	require.Zero(t, allocation.ExternalAttributedQuota)
	at := time.Now().Truncate(time.Hour).Unix()
	r.event(t, operation, 100, at-7200)
	r.settle(t, at-3600)
	input.ExternalEventID, input.IdempotencyKey = "late-evidence-resolved", "late-evidence-resolved"
	input.Proof, input.Reason = "verified provider fact and recovered original accounting", "continue unresolved original attribution"
	continued, err := ApplyAdtyExternalReversalForActor(input)
	require.NoError(t, err)
	require.NotEqual(t, first.Id, continued.Id)
	assert.Equal(t, "4", continued.ReversalDetails.Data.MainReferral.ResponsibleUSD.String(),
		"new evidence may finish the prior unresolved source without increasing the verified cumulative amount")
	assert.False(t, continued.ReversalDetails.Data.MainReferral.NeedsReview)
	require.NoError(t, db.First(&allocation, allocation.Id).Error)
	assert.EqualValues(t, 40*unit, allocation.ExternalAttributedQuota)
	var row model.ReferralCommission
	require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&row).Error)
	assert.Equal(t, "6", row.CommissionAmount.String())
	input.ExternalEventID, input.IdempotencyKey = "late-evidence-final-check", "late-evidence-final-check"
	last, err := ApplyAdtyExternalReversalForActor(input)
	require.NoError(t, err)
	assert.Zero(t, last.DeltaQuota)
	assert.True(t, last.ReversalDetails.Data.MainReferral.ResponsibleUSD.IsZero(), "a completed attribution is never applied again")
}

func TestPG18ApplyExternalReversalUsesCurrentPrincipalSiteForPersonalAndTeam(t *testing.T) {
	for _, teamOrder := range []bool{false, true} {
		for _, migrated := range []bool{false, true} {
			t.Run(fmt.Sprintf("team=%t/migrated=%t", teamOrder, migrated), func(t *testing.T) {
				db := openIsolatedServicePG18DB(t)
				require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}, &model.AdtyTeam{}))
				const unit int64 = 500_000
				owner, site := createR37SiteWithOwner(t, db, "external_original_site")
				root := model.User{Username: "external-current-site-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
				customer := model.User{Username: "external-current-site-customer", SiteId: site.Id, Status: common.UserStatusEnabled}
				require.NoError(t, db.Create(&root).Error)
				require.NoError(t, db.Create(&customer).Error)
				currentSite := site.Id
				operatingBefore := decimal.NewFromInt(100)
				if teamOrder {
					operatingBefore = decimal.Zero // team top-ups credit SharedQuota directly
				}
				if migrated {
					currentSite, operatingBefore = 0, decimal.Zero
					require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
					require.NoError(t, db.Model(&customer).Update("site_id", 0).Error)
				}
				require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletOperating).
					Update("balance", operatingBefore).Error)
				order := model.PaymentOrder{TradeNo: "external-current-site-order", UserId: customer.Id,
					SiteId: site.Id, SiteOwnerUserId: owner.Id, Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay,
					Business: model.AdtyBusinessWalletTopup, FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit,
					PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
				batch := model.AdtyFundBatch{UserId: customer.Id, OwnerType: model.AdtyBalanceOwnerUser, OwnerId: int64(customer.Id),
					SiteId: model.AdtyFundBatchSiteID(currentSite), Kind: model.AdtyFundBatchKindPrincipal,
					Source: order.TradeNo, Original: 100 * unit, Remaining: 100 * unit}
				var team model.AdtyTeam
				if teamOrder {
					team = model.AdtyTeam{SiteId: currentSite, LeaderUserId: customer.Id, Name: "external-current-site-team",
						Status: model.AdtyTeamStatusActive, SharedQuota: 100 * unit}
					require.NoError(t, db.Create(&team).Error)
					order.TeamId, order.Business = team.Id, model.AdtyBusinessTeamTopup
					batch.OwnerType, batch.OwnerId, batch.UserId, batch.Kind = model.AdtyBalanceOwnerTeam, team.Id, 0, "topup"
				} else {
					require.NoError(t, db.Model(&customer).Update("quota", 100*unit).Error)
				}
				require.NoError(t, db.Create(&order).Error)
				require.NoError(t, db.Create(&batch).Error)
				result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
					TradeNo: order.TradeNo, ExternalEventID: "external-current-site-40", CumulativeExternalAmount: "40",
					ExternalCurrency: "USD", Proof: "verified provider evidence", Reason: "original principal reversal",
					IdempotencyKey: "external-current-site-40", Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role},
				})
				require.NoError(t, err)
				assert.EqualValues(t, 40*unit, result.ReversalDetails.Data.ReclaimedPrincipalQuota)
				var operating model.AdtySiteWallet
				require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletOperating).Take(&operating).Error)
				var unsettled int64
				require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).
					Where("event_type = ? AND site_id = ? AND settled = ?", model.AdtyPrincipalEventTypeOperating, site.Id, false).
					Select("COALESCE(SUM(quota),0)").Scan(&unsettled).Error)
				if migrated || teamOrder {
					assert.True(t, operating.Balance.IsZero(), "only the payment's actual original financial backing can be reduced")
					assert.Zero(t, unsettled)
				} else {
					assert.Equal(t, "60", operating.Balance.Add(decimal.NewFromInt(unsettled).Div(common.QuotaPerUnitDecimal())).String(),
						"the original personal principal reduction must be committed with its operating event")
				}
				require.NoError(t, db.First(&batch, batch.Id).Error)
				assert.EqualValues(t, 60*unit, batch.Remaining)
				if teamOrder {
					require.NoError(t, db.First(&team, team.Id).Error)
					assert.EqualValues(t, 60*unit, team.SharedQuota)
				}
			})
		}
	}
}

func TestPG18ApplyExternalReversalReleasesOnlyUnspentGiftGuarantee(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}))
	const unit int64 = 500_000
	owner, site := createR37SiteWithOwner(t, db, "external_gift_guarantee")
	root := model.User{Username: "external-gift-guarantee-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "external-gift-guarantee-customer", SiteId: site.Id, Status: common.UserStatusEnabled, Quota: int(106 * unit)}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&customer).Error)
	order := model.PaymentOrder{TradeNo: "external-gift-guarantee-order", UserId: customer.Id, SiteId: site.Id, SiteOwnerUserId: owner.Id,
		Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), BonusUSD: decimal.NewFromInt(10), CreditQuota: 110 * unit,
		PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USDT"}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, customer.Id, model.AdtyFundBatchSiteID(site.Id), order.TradeNo, 100*unit, 10*unit))
	var bonus model.AdtyFundBatch
	require.NoError(t, db.Where("source = ? AND kind = ?", order.TradeNo, model.AdtyFundBatchKindBonus).Take(&bonus).Error)
	require.NoError(t, db.Model(&bonus).Update("remaining", 6*unit).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletOperating).
		Update("balance", decimal.NewFromInt(100)).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if _, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_reserve", RefType: "topup", RefID: order.TradeNo, HoldDelta: decimal.NewFromInt(10), IdempotencyKey: "external-original-gift-reserve",
		}); err != nil {
			return err
		}
		_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, decimal.NewFromInt(-4), AdtySiteWalletChange{
			Type: "gift_spend", RefType: "topup", RefID: order.TradeNo, HoldDelta: decimal.NewFromInt(-4), IdempotencyKey: "external-original-gift-spend",
		})
		return err
	}))
	result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo: order.TradeNo, ExternalEventID: "external-gift-guarantee-full", CumulativeExternalAmount: "100",
		ExternalCurrency: "USDT", Proof: "verified provider evidence", Reason: "original payment reversal",
		IdempotencyKey: "external-gift-guarantee-full", Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role},
	})
	require.NoError(t, err)
	assert.EqualValues(t, 6*unit, result.ReversalDetails.Data.ReclaimedBonusQuota)
	assert.EqualValues(t, 4*unit, result.ReversalDetails.Data.UnrecoveredBonusQuota)
	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).Take(&wallet).Error)
	assert.Equal(t, "496", wallet.Balance.String(), "the provider reversal cannot restore spent gift cost")
	assert.True(t, wallet.FrozenUSD.IsZero(), "only the six-dollar unspent hold is released")
	var releases decimal.Decimal
	require.NoError(t, db.Model(&model.AdtySiteWalletLedger{}).Where("site_id = ? AND ref_id = ? AND type = ?", site.Id, order.TradeNo, "gift_release").
		Select("COALESCE(SUM(hold_delta),0)").Scan(&releases).Error)
	assert.Equal(t, "-6", releases.String())
	var originalSpend model.AdtySiteWalletLedger
	require.NoError(t, db.Where("idempotency_key = ?", "external-original-gift-spend").Take(&originalSpend).Error)
	assert.Equal(t, "-4", originalSpend.Delta.String())
	assert.Equal(t, "-4", originalSpend.HoldDelta.String())
}

func TestPG18ApplyExternalReversalRetriesExpandedOriginalEventSet(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}))
	const unit int64 = 500_000
	const operation = "direct:arriving-original-event"
	root := model.User{Id: 14, Username: "arriving-original-event-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	order := model.PaymentOrder{TradeNo: "arriving-original-event-order", UserId: 12,
		Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
	require.NoError(t, db.Create(&order).Error)
	batch := model.AdtyFundBatch{UserId: 12, SiteId: model.AdtyFundBatchSiteID(0), Kind: model.AdtyFundBatchKindPrincipal,
		Source: order.TradeNo, Original: 100 * unit}
	require.NoError(t, db.Create(&batch).Error)
	allocation := model.AdtyFundAllocation{UserId: 12, BatchId: batch.Id, OperationId: operation,
		Kind: batch.Kind, Source: batch.Source, Held: 100 * unit, Settled: 100 * unit}
	require.NoError(t, db.Create(&allocation).Error)
	blocker := db.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	var customer model.User
	require.NoError(t, model.AdtyLockForUpdate(blocker).First(&customer, 12).Error)
	reachedUserLock := make(chan struct{}, 1)
	const callback = "external-reversal-arriving-original"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(query *gorm.DB) {
		if query.Statement.Table == "users" && query.Statement.Clauses["FOR"].Expression != nil {
			select {
			case reachedUserLock <- struct{}{}:
			default:
			}
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
	type outcome struct {
		row *model.AdtyFinancialAdjustment
		err error
	}
	result := make(chan outcome, 1)
	go func() {
		row, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
			TradeNo: order.TradeNo, ExternalEventID: "arriving-original-event-40", CumulativeExternalAmount: "40",
			ExternalCurrency: "USD", Proof: "verified provider evidence", Reason: "original source reversal",
			IdempotencyKey: "arriving-original-event-40", Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role},
		})
		result <- outcome{row, err}
	}()
	select {
	case <-reachedUserLock:
	case <-time.After(10 * time.Second):
		t.Fatal("external reversal did not reach the participant lock")
	}
	at := time.Now().Truncate(time.Hour).Unix()
	require.NoError(t, blocker.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume,
		OperationKey: operation, Direction: "spend", UserId: 12, AmountUSD: decimal.NewFromInt(100), Quota: 100 * unit, CreatedAt: at - 7200}).Error)
	require.NoError(t, blocker.Commit().Error)
	var applied outcome
	select {
	case applied = <-result:
	case <-time.After(15 * time.Second):
		t.Fatal("external reversal did not finish after the original event committed")
	}
	require.NoError(t, applied.err)
	require.NotNil(t, applied.row)
	assert.False(t, applied.row.ReversalDetails.Data.MainReferral.NeedsReview,
		"the stale pre-read must roll back and retry with the newly committed original event")
	require.NoError(t, db.First(&allocation, allocation.Id).Error)
	assert.EqualValues(t, 40*unit, allocation.ExternalAttributedQuota)
	r.settle(t, at-3600)
	r.assertCommissions(t, 6)
	var count int64
	require.NoError(t, db.Model(&model.AdtyFinancialAdjustment{}).Count(&count).Error)
	assert.EqualValues(t, 1, count, "the discovery retry cannot leave an extra financial adjustment")
}

func TestPG18ApplyExternalReversalShrinksPendingGiftBeforeFulfillment(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}, &model.AdtyManualRefund{}))
	const unit int64 = 500_000
	root := model.User{Username: "pending-gift-reversal-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "pending-gift-reversal-user", Status: common.UserStatusEnabled, Quota: int(100 * unit)}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&customer).Error)
	order := model.PaymentOrder{TradeNo: "external-pending-gift", UserId: customer.Id, Status: common.TopUpStatusSuccess,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), BonusUSD: decimal.NewFromInt(10), CreditQuota: 110 * unit,
		PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USDT", GiftFulfillmentStatus: model.AdtyGiftFulfillmentPending}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, customer.Id, model.AdtyFundBatchSiteID(0), order.TradeNo, 100*unit, 0))
	gift := model.AdtyGiftFulfillment{TradeNo: order.TradeNo, UserId: customer.Id, BonusUSD: decimal.NewFromInt(10),
		BonusQuota: 10 * unit, Status: model.AdtyGiftFulfillmentPending}
	require.NoError(t, db.Create(&gift).Error)
	apply := func(amount string) *model.AdtyFinancialAdjustment {
		t.Helper()
		key := "pending-gift-" + amount
		result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
			TradeNo: order.TradeNo, ExternalEventID: key, CumulativeExternalAmount: amount, ExternalCurrency: "USDT",
			Proof: "verified provider evidence", Reason: "original payment reversal", IdempotencyKey: key,
			Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: common.RoleRootUser},
		})
		require.NoError(t, err)
		return result
	}
	first := apply("40")
	require.NoError(t, db.First(&gift, gift.Id).Error)
	require.Equal(t, "6", gift.BonusUSD.String())
	require.EqualValues(t, 6*unit, gift.BonusQuota)
	require.Contains(t, gift.History, "shrunk_on_provider_reversal")
	require.Zero(t, first.ReversalDetails.Data.ReclaimedBonusQuota)
	require.Zero(t, first.ReversalDetails.Data.UnrecoveredBonusQuota)
	fulfilled, err := fulfillPendingAdtyGiftFulfillment(order.TradeNo)
	require.NoError(t, err)
	require.True(t, fulfilled)
	last := apply("100")
	require.EqualValues(t, 6*unit, last.ReversalDetails.Data.ReclaimedBonusQuota)
	require.Zero(t, last.ReversalDetails.Data.UnrecoveredBonusQuota)
	require.NoError(t, db.First(&customer, customer.Id).Error)
	require.Zero(t, customer.Quota)
}

func TestPG18ApplyExternalReversalLinksReviewedOrphan(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}, &model.AdtyManualRefund{}))
	const unit int64 = 500_000
	root := model.User{Username: "orphan-reversal-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "orphan-reversal-user", Status: common.UserStatusEnabled, Quota: int(100 * unit)}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&customer).Error)
	order := model.PaymentOrder{TradeNo: "external-reviewed-orphan", UserId: customer.Id, Status: common.TopUpStatusSuccess,
		Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100),
		PaidCurrency: "USD", GatewayTradeId: "original-gateway-trade"}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, customer.Id, model.AdtyFundBatchSiteID(0), order.TradeNo, 100*unit, 0))
	orphan := model.PaymentOrphanEvent{Provider: order.Provider, EventID: "reversal:original-gateway-trade",
		EventType: "payment_reversal", SessionID: order.GatewayTradeId, ReferenceID: order.TradeNo,
		Status: model.PaymentOrphanStatusPendingReview}
	require.NoError(t, db.Create(&orphan).Error)
	_, err := model.ResolvePaymentOrphanReviewForActor(orphan.ID, root.Id, root.Role, false, model.PaymentOrphanReviewRequest{
		Status: model.PaymentOrphanStatusPendingReview, TradeNo: order.TradeNo, ExternalAmount: "40", ExternalCurrency: "USD",
		Proof: "verified provider evidence", Note: "verified original gateway amount",
	})
	require.NoError(t, err)
	input := model.AdtyExternalReversalInput{TradeNo: order.TradeNo, ExternalEventID: orphan.EventID, CumulativeExternalAmount: "41",
		ExternalCurrency: "USD", Proof: "verified provider evidence", Reason: "reconcile original payment",
		IdempotencyKey: "reviewed-orphan", OrphanID: orphan.ID, Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role}}
	_, err = ApplyAdtyExternalReversalForActor(input)
	require.ErrorIs(t, err, model.ErrAdtyExternalReversalInvalid)
	require.NoError(t, db.First(&customer, customer.Id).Error)
	require.Equal(t, int(100*unit), customer.Quota)
	input.CumulativeExternalAmount = "40"
	result, err := ApplyAdtyExternalReversalForActor(input)
	require.NoError(t, err)
	require.NoError(t, db.First(&orphan, orphan.ID).Error)
	require.Equal(t, "reversal_reconciled", orphan.Status)
	require.Len(t, orphan.ReviewHistory(), 2)
	review, err := common.Marshal(orphan.FindReview(orphan.ReviewID))
	require.NoError(t, err)
	require.Contains(t, string(review), fmt.Sprintf(`"adjustment_id":%d`, result.Id))
	offset, err := model.AdtyExternalRefundOffsetForRowsTx(db, &order, nil)
	require.NoError(t, err)
	require.Zero(t, offset)
}

func TestPG18ApplyExternalReversalClawsBackOriginalSiteInvite(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}, &model.AdtySiteEarningEvent{}))
	require.NoError(t, db.Create(&model.User{Id: 13, Username: "original-site-invite-owner", Status: common.UserStatusEnabled}).Error)
	root := model.User{Id: 14, Username: "original-site-invite-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	const unit int64 = 500_000
	const operation = "direct:external-site-invite"
	order := model.PaymentOrder{TradeNo: "external-site-invite-order", UserId: 12, SiteId: 22, SiteOwnerUserId: 13,
		Status: common.TopUpStatusSuccess, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * unit, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
	require.NoError(t, db.Create(&order).Error)
	batch := model.AdtyFundBatch{UserId: 12, SiteId: model.AdtyFundBatchSiteID(22), Kind: model.AdtyFundBatchKindPrincipal,
		Source: order.TradeNo, Original: 100 * unit}
	require.NoError(t, db.Create(&batch).Error)
	allocation := model.AdtyFundAllocation{UserId: 12, BatchId: batch.Id, OperationId: operation, Kind: batch.Kind,
		Source: batch.Source, Held: 100 * unit, Settled: 100 * unit}
	require.NoError(t, db.Create(&allocation).Error)
	at := time.Now().Truncate(time.Hour).Unix()
	r.event(t, operation, 100, at-7200)
	r.settle(t, at-3600)
	setTestPartnerFreezeDays(t, 7)
	_, parent := createR37SiteWithOwner(t, db, "external_invite_parent")
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", 22).
		Updates(map[string]any{"referrer_site_id": parent.Id, "referrer_rate": decimal.NewFromInt(5), "referrer_bound_at": at - 7300}).Error)
	sale := model.AdtySiteEarningEvent{OperationKey: operation, RootOperationKey: operation, SiteId: 22,
		SiteOwnerUserId: 13, UserId: 12, Quota: int(100 * unit), Markup: 2, CostFactor: 1,
		Day: time.Unix(at-7200, 0).In(model.AdtyBusinessLocation(db)).Format(time.DateOnly), CreatedAt: at - 7200}
	require.NoError(t, db.Create(&sale).Error)
	slot := time.Unix(at-7200, 0).In(model.AdtyBusinessLocation(db)).Format("2006-01-02T15")
	_, err := settleAdtySiteHourStep1(22, slot, at-3600, at-3600)
	require.NoError(t, err)
	require.NoError(t, db.First(&sale, "operation_key = ?", operation).Error)
	require.True(t, sale.Projected)
	require.Equal(t, "50", sale.SpreadRefundableUSD.String())
	var commission model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND invitee_user_id = ?", model.ReferralProgramSiteInvite, 12).Take(&commission).Error)
	require.Equal(t, "10", commission.CommissionAmount.String())
	result, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo: order.TradeNo, ExternalEventID: "external-site-invite-40", CumulativeExternalAmount: "40",
		ExternalCurrency: "USD", Proof: "verified provider evidence", Reason: "provider reversal", IdempotencyKey: "external-site-invite-40",
		Actor: model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role},
	})
	require.NoError(t, err)
	require.Equal(t, "4", result.ReversalDetails.Data.SiteInvite.ResponsibleUSD.String())
	require.NoError(t, db.First(&commission, commission.Id).Error)
	require.Equal(t, "4", commission.ClawedUSD.String())
	require.Equal(t, "20", result.ReversalDetails.Data.SiteSpread.RecoveredUSD.String())
	require.Equal(t, "1", result.ReversalDetails.Data.SitePartner.ResponsibleUSD.String())
	require.Equal(t, "1", result.ReversalDetails.Data.SitePartner.RecoveredUSD.String())
	require.NoError(t, db.First(&allocation, allocation.Id).Error)
	require.EqualValues(t, 40*unit, allocation.ExternalAttributedQuota)
	require.NoError(t, db.First(&sale, "operation_key = ?", operation).Error)
	require.Equal(t, "30", sale.SpreadRefundableUSD.String())
}

func TestPG18ReferralRefundSharesOriginalReversalBudget(t *testing.T) {
	for _, tc := range []struct {
		name                                        string
		original, quota, external, absorbed, refund int64
		gross, want                                 string
		conflict, unsettled, legacyZero             bool
	}{
		{name: "cumulative_rounding", original: 3, quota: 3, external: 1, refund: 1, gross: "0.000001", want: "0.000001"},
		{name: "shared_limit", original: 50_000_000, quota: 50_000_000, external: 20_000_000, refund: 35_000_000, gross: "10", conflict: true},
		{name: "unposted_shared_limit", original: 50_000_000, quota: 50_000_000, external: 20_000_000, refund: 35_000_000, gross: "0", conflict: true, unsettled: true},
		{name: "already_absorbed", original: 50_000_000, quota: 30_000_000, external: 20_000_000, absorbed: 20_000_000, refund: 15_000_000, gross: "6", want: "3"},
		{name: "zero_commission_still_consumes_basis", original: 50_000_000, quota: 50_000_000, external: 20_000_000, absorbed: 20_000_000, refund: 10_000_000, gross: "0", want: "0"},
		{name: "legacy_zero_basis", original: 50_000_000, refund: 10_000_000, gross: "0", want: "0", legacyZero: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			basis := referralSpendBasis{TradeNo: "original-posting", Gross: decimal.RequireFromString(tc.gross), Quota: tc.quota,
				ExternalReversed: tc.external, ExternalAbsorbed: tc.absorbed}
			data, err := common.Marshal(basis)
			require.NoError(t, err)
			if tc.legacyZero {
				data = []byte(`{"gross":"0"}`)
			}
			spend := model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "direct:shared-reversal-budget",
				Direction: "spend", UserId: 12, SiteId: 0, Quota: tc.original, Settled: !tc.unsettled, Metadata: string(data)}
			require.NoError(t, db.Create(&spend).Error)
			refund := model.AdtyOperatingPrincipalEvent{UserId: 12, SiteId: 0}
			var delta decimal.Decimal
			err = db.Transaction(func(tx *gorm.DB) error {
				_, amount, reverseErr := reverseReferralSpendTx(tx, refund, spend.OperationKey, tc.refund)
				delta = amount
				return reverseErr
			})
			if tc.conflict {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, delta.String())
			}
			require.NoError(t, db.First(&spend, spend.Id).Error)
			var stored referralSpendBasis
			require.NoError(t, common.UnmarshalJsonStr(spend.Metadata, &stored))
			if tc.conflict {
				assert.Zero(t, stored.Returned)
			} else {
				assert.Equal(t, tc.refund, stored.Returned)
			}
			assert.Equal(t, tc.external, stored.ExternalReversed)
			assert.Equal(t, tc.absorbed, stored.ExternalAbsorbed)
		})
	}
}

func TestPG18ReferralAccountingSeparatesProviderReversalFromRefund(t *testing.T) {
	type reversalStep struct {
		cause              model.ReferralReversalCause
		quota              int64
		want               string
		returned, external int64
		conflict           bool
	}
	for _, tc := range []struct {
		name                      string
		site                      int
		original, quota, absorbed int64
		gross                     string
		unsettled                 bool
		steps                     []reversalStep
	}{
		{name: "posted_main_original_basis", original: 50_000_000, quota: 50_000_000, gross: "10", steps: []reversalStep{
			{model.ReferralReversalVerifiedProvider, 20_000_000, "4", 0, 20_000_000, false},
			{model.ReferralReversalSettledConsumeRefund, 15_000_000, "3", 15_000_000, 20_000_000, false},
			{model.ReferralReversalVerifiedProvider, 15_000_000, "3", 15_000_000, 35_000_000, false},
			{model.ReferralReversalVerifiedProvider, 1, "0", 15_000_000, 35_000_000, true},
		}},
		{name: "unposted_site", site: 22, original: 50_000_000, quota: 50_000_000, gross: "0", unsettled: true, steps: []reversalStep{
			{model.ReferralReversalVerifiedProvider, 20_000_000, "0", 0, 20_000_000, false},
			{model.ReferralReversalSettledConsumeRefund, 15_000_000, "0", 15_000_000, 20_000_000, false},
			{model.ReferralReversalVerifiedProvider, 15_000_001, "0", 15_000_000, 20_000_000, true},
		}},
		{name: "initial_posting_already_absorbed", site: 22, original: 50_000_000, quota: 30_000_000, absorbed: 20_000_000, gross: "6", steps: []reversalStep{
			{model.ReferralReversalVerifiedProvider, 10_000_000, "2", 0, 30_000_000, false},
			{model.ReferralReversalSettledConsumeRefund, 20_000_000, "4", 20_000_000, 30_000_000, false},
		}},
		{name: "main_cumulative_rounding", original: 3, quota: 3, gross: "0.000001", steps: []reversalStep{
			{model.ReferralReversalVerifiedProvider, 1, "0", 0, 1, false},
			{model.ReferralReversalSettledConsumeRefund, 1, "0.000001", 1, 1, false},
			{model.ReferralReversalVerifiedProvider, 1, "0", 1, 2, false},
		}},
		{name: "zero_commission", original: 50_000_000, quota: 50_000_000, gross: "0", steps: []reversalStep{
			{model.ReferralReversalVerifiedProvider, 20_000_000, "0", 0, 20_000_000, false},
			{model.ReferralReversalSettledConsumeRefund, 30_000_000, "0", 30_000_000, 20_000_000, false},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			basis := referralSpendBasis{TradeNo: "original-posting", Gross: decimal.RequireFromString(tc.gross), Quota: tc.quota,
				ExternalReversed: tc.absorbed, ExternalAbsorbed: tc.absorbed}
			data, err := common.Marshal(basis)
			require.NoError(t, err)
			spend := model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume,
				OperationKey: "direct:provider-vs-refund", Direction: "spend", UserId: 12, SiteId: tc.site,
				Quota: tc.original, Settled: !tc.unsettled, Metadata: string(data)}
			require.NoError(t, db.Create(&spend).Error)
			for _, step := range tc.steps {
				var amount decimal.Decimal
				err := db.Transaction(func(tx *gorm.DB) error {
					// Both entry paths use the same original commission basis.
					var wanted decimal.Decimal
					var err error
					if step.cause == model.ReferralReversalVerifiedProvider {
						var locked model.AdtyOperatingPrincipalEvent
						if err := model.AdtyLockForUpdate(tx).First(&locked, spend.Id).Error; err != nil {
							return err
						}
						_, wanted, err = reverseReferralSpendAccountingTx(tx, locked, step.cause, step.quota)
					} else {
						_, wanted, err = reverseReferralSpendTx(tx, model.AdtyOperatingPrincipalEvent{UserId: 12, SiteId: tc.site}, spend.OperationKey, step.quota)
					}
					amount = wanted
					return err
				})
				if step.conflict {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					assert.Equal(t, step.want, amount.String())
				}
				require.NoError(t, db.First(&spend, spend.Id).Error)
				var stored referralSpendBasis
				require.NoError(t, common.UnmarshalJsonStr(spend.Metadata, &stored))
				assert.Equal(t, step.returned, stored.Returned, "only genuine consumption refunds advance returned quota")
				assert.Equal(t, step.external, stored.ExternalReversed, "provider reversals have their own cumulative counter")
				assert.Equal(t, tc.absorbed, stored.ExternalAbsorbed)
			}
		})
	}
}

func TestReferralEstimateUsesAlreadySettledSameHourBasis(t *testing.T) {
	for _, pg18 := range []bool{false, true} {
		for _, site := range []int{0, 22} {
			for _, withMetadata := range []bool{false, true} {
				t.Run(fmt.Sprintf("pg=%t/site=%d/net=%t", pg18, site, withMetadata), func(t *testing.T) {
					r := newReferralConsumeFixture(t, site)
					if pg18 {
						r = seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
					}
					if site != 0 {
						require.NoError(t, model.SaveAdtySiteReferralRateTx(r.db, model.AdtySiteReferralRate{SiteId: site, Enabled: true, Rate: decimal.New(1, -3)}))
					}
					start := time.Now().Add(-2 * time.Hour).Truncate(time.Hour)
					slot := start.In(common.BusinessLocation).Format("2006-01-02T15")
					settle := func() {
						var err error
						if site == 0 {
							_, err = settleMainReferralConsumeHourTx(slot, start.Add(time.Hour).Unix(), time.Now().Unix())
						} else {
							_, err = settleSiteInviteConsumeHourTx(slot, start.Add(time.Hour).Unix(), time.Now().Unix(), site)
						}
						require.NoError(t, err)
					}
					first := model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, Direction: "spend", OperationKey: "rounded-first", UserId: 12, SiteId: site, Quota: 2, AmountUSD: decimal.New(4, -6), CreatedAt: start.Unix() + 10}
					require.NoError(t, r.db.Create(&first).Error)
					settle()
					second := first
					second.Id, second.OperationKey, second.CreatedAt, second.Settled = 0, "rounded-second", start.Unix()+20, false
					if withMetadata {
						second.Metadata = `{"gross":"0","quota":2,"returned":0}`
					}
					require.NoError(t, r.db.Create(&second).Error)
					estimate := func() decimal.Decimal {
						var amount decimal.Decimal
						var err error
						if site == 0 {
							amount, err = GetAdtyMainReferralPendingHourUSD(3)
						} else {
							amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
						}
						require.NoError(t, err)
						return amount
					}
					want := decimal.New(1, -6)
					if site != 0 {
						want = decimal.New(1, -8)
					}
					require.True(t, estimate().Equal(want), "preview must include prior eligible zero-rounded basis: got %s, want %s", estimate(), want)
					require.True(t, estimate().Equal(want), "preview is read-only")
					settle()
					var posted decimal.Decimal
					require.NoError(t, r.db.Model(&model.ReferralCommission{}).Select("COALESCE(SUM(commission_amount),0)").Scan(&posted).Error)
					require.True(t, posted.Equal(want), "actual posting %s must match preview %s", posted, want)
					for index, at := range []int64{start.Add(-time.Hour).Unix() + 30, start.Add(time.Hour).Unix() + 30} {
						event := second
						event.Id, event.OperationKey, event.CreatedAt = 0, fmt.Sprintf("separate-hour-%d", index), at
						require.NoError(t, r.db.Create(&event).Error)
					}
					require.True(t, estimate().IsZero(), "separate delivery hours must round separately")
					otherHour := start.Add(-2 * time.Hour)
					other := model.ReferralCommission{ProgramKind: model.ReferralProgramMain, AffiliateId: 3, AffiliateUserId: 11, InviteeUserId: 12, SourceType: model.ReferralSourceConsume,
						SourceTradeNo: "different-rate", HourSlot: otherHour.In(common.BusinessLocation).Format("2006-01-02T15"), Rate: decimal.NewFromInt(5), Status: model.ReferralCommissionStatusAvailable,
						SettlementBaseAmount: decimal.New(4, -6), BaseAmount: decimal.New(4, -6)}
					if site != 0 {
						other.ProgramKind, other.SiteId, other.Rate = model.ReferralProgramSiteInvite, site, decimal.New(2, -3)
					}
					require.NoError(t, r.db.Create(&other).Error)
					event := second
					event.Id, event.OperationKey, event.CreatedAt = 0, "same-hour-different-rate", otherHour.Unix()+30
					require.NoError(t, r.db.Create(&event).Error)
					require.True(t, estimate().IsZero(), "prior basis at another rate must not enter the current group")
				})
			}
		}
	}
}

func TestReferralEstimatePriorBasisAndPendingReturnCancelIncrement(t *testing.T) {
	r := newReferralConsumeFixture(t, 0)
	start := time.Now().Add(-2 * time.Hour).Truncate(time.Hour)
	slot := start.In(common.BusinessLocation).Format("2006-01-02T15")
	for i := range 2 {
		event := model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, Direction: "spend", OperationKey: fmt.Sprintf("increment-spend-%d", i), UserId: 12, Quota: 2, AmountUSD: decimal.New(4, -6), CreatedAt: start.Unix() + int64(10+i)}
		require.NoError(t, r.db.Create(&event).Error)
		if i == 0 {
			_, err := settleMainReferralConsumeHourTx(slot, start.Add(time.Hour).Unix(), time.Now().Unix())
			require.NoError(t, err)
		}
	}
	refund := model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, Direction: "refund", OperationKey: "increment-refund", UserId: 12, Quota: -2, AmountUSD: decimal.New(-4, -6), CreatedAt: start.Unix() + 20}
	require.NoError(t, r.db.Create(&refund).Error)
	estimate, err := GetAdtyMainReferralPendingHourUSD(3)
	require.NoError(t, err)
	require.True(t, estimate.IsZero(), "pending return cancels the incremental rounded commission, got %s", estimate)
	_, err = settleMainReferralConsumeHourTx(slot, start.Add(time.Hour).Unix(), time.Now().Unix())
	require.NoError(t, err)
	var posted, reversed decimal.Decimal
	require.NoError(t, r.db.Model(&model.ReferralCommission{}).Select("COALESCE(SUM(commission_amount + offset_applied_usd),0)").Scan(&posted).Error)
	require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&reversed).Error)
	require.True(t, posted.Sub(reversed).IsZero(), "posted %s, reversed %s", posted, reversed)
}

func TestReferralRefundRoundsCumulativeOriginalCommission(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			require.NoError(t, r.db.AutoMigrate(&model.PaymentOrder{}))
			require.NoError(t, r.db.Create(&model.PaymentOrder{UserId: 12, SiteId: site, TradeNo: "paid"}).Error)
			at := time.Now().Unix()
			delta := func(op, origin string, quota int64) {
				require.NoError(t, adtyRecordPrincipalConsumeEventsTx(r.db, 12, op, []model.AdtyPrincipalBatchDelta{{SiteId: site, Source: "paid", Quota: quota, OriginalOperation: origin}}))
			}
			delta("first", "", 3)
			delta("second", "", 22)
			r.settle(t, at+3600)
			r.rate(t, 5)
			for i := 0; i < 22; i++ {
				delta(fmt.Sprintf("refund-%d", i), "second", -1)
				r.settle(t, at+7200)
			}
			var debt decimal.Decimal
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
			want := decimal.RequireFromString("0.000004") // 5 micros posted, 1 attributed to first
			if site > 0 {
				want = decimal.RequireFromString("0.00000440")
			}
			require.True(t, want.Equal(debt), "partial refunds accumulated %s, want %s", debt, want)
		})
	}
}

func TestRefundOnlyUsesConsumptionBeforeEachReturn(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			end := time.Now().Unix()
			r.event(t, "early-refund", -100, end-3)
			r.event(t, "new-spend", 100, end-2)
			r.event(t, "later-refund", -10, end-1)
			var amount decimal.Decimal
			var err error
			if site == 0 {
				amount, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.NoError(t, err)
			require.Equal(t, "9", amount.String())
			r.settle(t, end)
			r.settle(t, end)
			r.assertCommissions(t, 10)
			var debt decimal.Decimal
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
			require.Equal(t, "1", debt.String())
		})
	}
}

func TestReferralEstimateRoundsSameBatchUnlinkedRefundLikePosting(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			want := decimal.New(1, -6)
			if site != 0 {
				require.NoError(t, model.SaveAdtySiteReferralRateTx(r.db, model.AdtySiteReferralRate{SiteId: site, Enabled: true, Rate: decimal.New(1, -3)}))
				want = decimal.New(1, -8)
			}
			at := time.Now().Unix()
			for i, e := range []struct {
				direction string
				quota     int64
			}{{"spend", 3}, {"refund", -1}} {
				require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume,
					Direction: e.direction, OperationKey: e.direction, UserId: 12, SiteId: site, Quota: e.quota, AmountUSD: decimal.New(e.quota*2, -6), CreatedAt: at - 2 + int64(i)}).Error)
			}
			var amount decimal.Decimal
			var err error
			if site == 0 {
				amount, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.NoError(t, err)
			require.True(t, amount.IsZero(), "estimated %s", amount)
			r.settle(t, at)
			var debt decimal.Decimal
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
			require.True(t, want.Equal(debt), "posted clawback %s", debt)
		})
	}
}

func TestReferralUnlinkedRefundWithMixedHistoricalRatesStaysPending(t *testing.T) {
	r := newReferralConsumeFixture(t, 0)
	now := time.Now().Unix()
	r.event(t, "first", 100, now-8000)
	r.settle(t, now-7200)
	r.rate(t, 20)
	r.event(t, "second", 100, now-4000)
	r.settle(t, now-3600)
	r.event(t, "old-unlinked-refund", -50, now-10)
	_, err := settleMainReferralConsumeHourTx("legacy-review", now, now)
	require.ErrorContains(t, err, "multiple historical commission rates")
	var outstanding int64
	require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ? AND settled = ?", "old-unlinked-refund", false).Count(&outstanding).Error)
	require.EqualValues(t, 1, outstanding)
}

func TestReferralLegacyRefundIncludesSameBatchChargeRate(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			at := time.Now().Unix()
			r.event(t, "paid-at-ten", 100, at-4000)
			r.settle(t, at-3600)
			r.rate(t, 20)
			r.event(t, "pending-at-twenty", 100, at-20)
			r.event(t, "unlinked", -50, at-10)
			var err error
			if site == 0 {
				_, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				_, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.ErrorIs(t, err, errReferralRefundNeedsReview)
			if site == 0 {
				_, err = settleMainReferralConsumeHourTx("mixed", at, at)
			} else {
				_, err = settleSiteInviteConsumeHourTx("mixed", at, at, site)
			}
			require.ErrorIs(t, err, errReferralRefundNeedsReview)
			r.assertCommissions(t, 10)
		})
	}
}

func TestReferralExactReturnCannotSpendSameBatchNewCommission(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			at := time.Now().Unix()
			r.event(t, "original", 100, at-8000)
			r.settle(t, at-7200)
			r.event(t, "legacy-exhausts-original", -100, at-4000)
			r.settle(t, at-3600)
			r.event(t, "new-spend", 300, at-30)
			r.event(t, "exact-original", -100, at-20)
			require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "exact-original").
				Update("metadata", `{"sources":{"original":50000000}}`).Error)
			r.event(t, "smaller-unlinked-return", -10, at-10)
			var amount decimal.Decimal
			var err error
			if site == 0 {
				amount, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.NoError(t, err)
			// New gross 30, previously outstanding debt 10, new unlinked clawback 1.
			require.Equal(t, "19", amount.String())
			r.settle(t, at)
			var total decimal.Decimal
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd), 0)").Scan(&total).Error)
			require.Equal(t, "11", total.String())
		})
	}
}

func TestPG18SiteReferralProfileShowsUnresolvedRefundWithoutHidingAccount(t *testing.T) {
	r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), 22)
	now := time.Now().Unix()
	r.event(t, "first", 100, now-9000)
	r.settle(t, now-8000)
	r.rate(t, 20)
	r.event(t, "second", 100, now-7000)
	r.settle(t, now-6000)
	r.event(t, "unlinked-refund", -50, now-10)

	profile, err := GetAdtySiteCustomerReferralProfile(11)
	require.NoError(t, err)
	require.EqualValues(t, 1, profile.InvitedCount)
	data, err := common.Marshal(profile)
	require.NoError(t, err)
	var response map[string]any
	require.NoError(t, common.Unmarshal(data, &response))
	require.Equal(t, true, response["pending_hour_needs_review"])
	require.NotContains(t, response, "pending_hour_usd")
	r.assertCommissions(t, 30)
	var refund model.AdtyOperatingPrincipalEvent
	require.NoError(t, r.db.Where("operation_key = ?", "unlinked-refund").Take(&refund).Error)
	require.False(t, refund.Settled)
}

func TestPG18ReferralConcurrentDeliveryAndRefund(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	at := time.Now().Unix()
	require.NoError(t, db.Create(&model.Task{ID: 1, UserId: 12, Status: model.TaskStatusInProgress}).Error)
	require.NoError(t, db.Create(&model.BillingOperation{OperationKey: "initial", UserId: 12, Kind: "request", ReferenceId: 1, State: model.BillingSettled}).Error)
	r.event(t, "initial", 100, at-10)
	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: "paid", UserId: 12}).Error)
	refund := func(tx *gorm.DB, key string) error {
		return adtyRecordPrincipalConsumeEventsTx(tx, 12, key, []model.AdtyPrincipalBatchDelta{{Source: "paid", OriginalOperation: "initial", Quota: -20 * common.FixedQuotaPerUnit}})
	}
	final := db.Begin()
	require.NoError(t, final.Error)
	defer final.Rollback()
	require.NoError(t, final.Model(&model.Task{}).Where("id = 1").Update("status", model.TaskStatusSuccess).Error)
	require.NoError(t, refund(final, "final-adjust"))
	r.settle(t, at+3600) // pending charge is visible, uncommitted delivery is not
	r.assertCommissions(t, 0)
	require.NoError(t, final.Commit().Error)
	r.settle(t, at+3600)
	r.assertCommissions(t, 8)
	r.rate(t, 5)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return refund(tx, "later-refund") }))
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := settleMainReferralConsumeHourTx("pg-replay", at+7200, at+7200)
			results <- err
		}()
	}
	for i := 0; i < 2; i++ {
		require.NoError(t, <-results)
	}
	var debt decimal.Decimal
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
	require.True(t, debt.Equal(decimal.NewFromInt(2)), "concurrent refund reversed %s", debt)
}

func TestSplitTinyReferralSpendsRetainRoundingBasis(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			want := decimal.New(1, -6)
			if site != 0 {
				require.NoError(t, model.SaveAdtySiteReferralRateTx(r.db, model.AdtySiteReferralRate{SiteId: site, Enabled: true, Rate: decimal.New(1, -3)}))
				want = decimal.New(1, -8)
			}
			end := time.Now().Unix()
			for _, key := range []string{"tiny-first", "tiny-second"} {
				require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume,
					Direction: "spend", OperationKey: key, UserId: 12, SiteId: site, Quota: 2, AmountUSD: decimal.New(4, -6), CreatedAt: end - 1}).Error)
				r.settle(t, end)
			}
			r.settle(t, end)
			var rows []model.ReferralCommission
			require.NoError(t, r.db.Order("id").Find(&rows).Error)
			require.Len(t, rows, 2)
			require.True(t, rows[0].CommissionAmount.IsZero())
			require.True(t, rows[1].CommissionAmount.Equal(want), "posted %s, want %s", rows[1].CommissionAmount, want)
			require.NotNil(t, rows[0].RefundableCommissionUSD)
			require.True(t, rows[0].RefundableCommissionUSD.IsZero())
		})
	}
}

func TestRefundEstimateUsesPostedCommission(t *testing.T) {
	for _, database := range []string{"offline", "postgres18"} {
		for _, site := range []int{0, 22} {
			t.Run(fmt.Sprintf("%s/site%d", database, site), func(t *testing.T) {
				var r referralConsumeFixture
				if database == "postgres18" {
					r = seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
				} else {
					r = newReferralConsumeFixture(t, site)
				}
				at := time.Now().Truncate(time.Hour).Unix()
				r.event(t, "posted-at-ten-percent", 100, at-7200)
				r.settle(t, at-3600)
				r.rate(t, 20)
				// One invitee's refund reduces the same inviter's pending
				// commissions even if all new spending belongs to someone else.
				require.NoError(t, r.db.Create(&model.User{Id: 14, SiteId: site, Username: "ref14", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
				require.NoError(t, r.db.Create(&model.ReferralBinding{SiteId: site, AffiliateId: 3, InviterUserId: 11, InviteeUserId: 14}).Error)
				require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "new-at-twenty-percent", Direction: "spend", UserId: 14, SiteId: site, AmountUSD: decimal.NewFromInt(100), Quota: 100 * common.FixedQuotaPerUnit, CreatedAt: at - 10}).Error)
				assertEstimate := func(expected string) {
					t.Helper()
					var estimate decimal.Decimal
					var err error
					if site == 0 {
						estimate, err = GetAdtyMainReferralPendingHourUSD(3)
					} else {
						estimate, err = GetAdtySiteInvitePendingHourUSD(site, 11)
					}
					require.NoError(t, err)
					require.Equal(t, expected, estimate.String())
				}
				refund := func(name string, when int64) {
					r.event(t, name, -25, when)
					require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", name).
						Update("metadata", `{"sources":{"posted-at-ten-percent":12500000}}`).Error)
				}
				refund("before-joining", at-2)
				assertEstimate("17.5")
				require.NoError(t, r.db.AutoMigrate(&model.AdtyTeamMember{}))
				require.NoError(t, r.db.Create(&model.AdtyTeamMember{TeamId: 1, UserId: 12, ReferralCutoffAt: at}).Error)
				refund("after-joining", at+2)
				assertEstimate("15")
				assertEstimate("15") // Previews must not consume the original refund allowance.
				r.settle(t, at+3600)
				assertEstimate("0")
				var original model.ReferralCommission
				require.NoError(t, r.db.Where("invitee_user_id = ?", 12).First(&original).Error)
				require.NotNil(t, original.RefundableCommissionUSD)
				require.Equal(t, "5", original.RefundableCommissionUSD.String())
			})
		}
	}
}

// A refund that needs reconciliation holds back only its own invitee: other
// invitees' matured commissions still release on schedule and the hourly run
// reports the dispute instead of failing.
func TestReferralDisputedRefundHoldsOnlyItsInvitee(t *testing.T) {
	r := newReferralConsumeFixture(t, 0)
	require.NoError(t, r.db.AutoMigrate(&model.SystemTask{}, &model.AdtyHourlySettlementRun{}, &model.AdtySiteEarningEvent{}))
	require.NoError(t, r.db.Create(&model.User{Id: 14, Username: "ref14", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, r.db.Create(&model.ReferralBinding{AffiliateId: 3, InviterUserId: 11, InviteeUserId: 14}).Error)
	require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.freeze_days": "1"}))
	now := time.Now()
	start := now.Add(-72 * time.Hour).Unix()
	r.event(t, "disputed-first", 100, start-20)
	require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "other-spend",
		Direction: "spend", UserId: 14, AmountUSD: decimal.NewFromInt(100), Quota: 100 * 500000, CreatedAt: start - 20}).Error)
	r.settle(t, start)
	r.rate(t, 20)
	require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.freeze_days": "1"}))
	r.event(t, "disputed-second", 100, start+100)
	r.settle(t, start+200)
	r.event(t, "disputed-unlinked-refund", -50, now.Add(-2*time.Hour).Unix())

	summary, err := RunAdtyHourlySettlement(now)
	require.NoError(t, err)
	assert.True(t, summary.ReferralRefundsNeedReview)

	status := func(invitee int) []string {
		var got []string
		require.NoError(t, r.db.Model(&model.ReferralCommission{}).Where("invitee_user_id = ?", invitee).Order("id").Pluck("status", &got).Error)
		return got
	}
	assert.Equal(t, []string{model.ReferralCommissionStatusAvailable}, status(14))
	assert.Equal(t, []string{model.ReferralCommissionStatusPending, model.ReferralCommissionStatusPending}, status(12))
	var outstanding int64
	require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ? AND settled = ?", "disputed-unlinked-refund", false).Count(&outstanding).Error)
	assert.EqualValues(t, 1, outstanding)

	// The administrative release of the disputed invitee's commission still waits.
	released, err := ReleaseMainReferralsAfterHourlyRefunds(now, nil)
	require.NoError(t, err)
	assert.Zero(t, released)
	assert.Equal(t, []string{model.ReferralCommissionStatusPending, model.ReferralCommissionStatusPending}, status(12))
}

func TestPG18ZeroDayManualCommissionReleaseWaitsForRefunds(t *testing.T) {
	for _, mode := range []string{"main", "site_covered", "site_risk", "site_restore"} {
		t.Run(mode, func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			siteID := 22
			if mode == "main" {
				siteID = 0
			}
			r := seedReferralConsumeFixture(t, db, siteID)
			now := time.Now().Unix()
			r.event(t, "unresolved-refund", -10, now-7200)
			var row model.ReferralCommission
			if siteID == 0 {
				row = model.ReferralCommission{ProgramKind: model.ReferralProgramMain, AffiliateId: 3, AffiliateUserId: 11, InviteeUserId: 12, SourceType: model.ReferralSourceConsume,
					SourceTradeNo: "manual-zero-day", Status: model.ReferralCommissionStatusRiskHeld, CommissionAmount: decimal.NewFromInt(10), CreatedAt: now - 10800, SettleAt: now - 10800}
				require.NoError(t, db.Create(&row).Error)
				account, err := model.FindReferralCommissionAccount(db, 3)
				require.NoError(t, err)
				account.PendingAmount = decimal.NewFromInt(10)
				rawAccount := model.FromReferralCommissionAccount(*account)
				require.NoError(t, db.Save(&rawAccount).Error)
			} else {
				require.NoError(t, db.Create(&model.User{Id: 13, Username: "owner13", Status: common.UserStatusEnabled}).Error)
				aff := model.FromAdtySiteReferralAffiliate(model.AdtySiteReferralAffiliate{SiteId: siteID, UserId: 11, Status: model.AdtySiteAffiliateStatusApproved, SettlementEnabled: mode != "site_restore", WithdrawalEnabled: true})
				require.NoError(t, db.Create(&aff).Error)
				status := model.AdtySiteCommissionCovered
				covered, coveredAt := decimal.NewFromInt(10), now-10800
				if mode == "site_risk" {
					status, covered, coveredAt = model.AdtySiteCommissionRiskHeld, decimal.Zero, 0
				}
				row = model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{SiteId: siteID, InviterId: 11, InviteeId: 12, TradeNo: "manual-zero-day",
					Status: status, AmountUSD: decimal.NewFromInt(10), CoveredUSD: covered, EarningsHoldUSD: covered, ObservationDays: 0, CoveredAt: coveredAt, AvailableAt: coveredAt, CreatedAt: now - 10800})
				require.NoError(t, db.Create(&row).Error)
				require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletEarnings).Update("frozen_usd", covered).Error)
			}
			if mode == "main" {
				require.NoError(t, ReleaseMainReferralRiskHeldCommission(int(row.Id), 99, "verified risk", "", ""))
			} else if mode == "site_restore" {
				require.NoError(t, UpdateAdtyOwnerSiteReferralAffiliate(siteID, 13, 11, AdtySiteAffiliateUpdateInput{Action: "restore_settlement", Reason: "verified risk"}, "", ""))
			} else {
				require.NoError(t, ReleaseSiteInviteRiskHeldCommission(siteID, 13, int64(row.Id), "verified risk", "", ""))
			}
			require.NoError(t, db.First(&row, row.Id).Error)
			expected := model.AdtySiteCommissionCovered
			if mode == "main" {
				expected = model.ReferralCommissionStatusPending
			}
			assert.Equal(t, expected, row.Status, "unresolved refunds must stay ahead of available commission")
			if mode == "main" {
				account, err := model.FindReferralCommissionAccount(db, 3)
				require.NoError(t, err)
				assert.True(t, account.AvailableAmount.IsZero())
			}
			require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "unresolved-refund").Update("settled", true).Error)
			for range 2 {
				if mode == "main" {
					_, err := ReleaseMainReferralsAfterHourlyRefunds(time.Unix(now+7200, 0), nil)
					require.NoError(t, err)
				} else {
					require.NoError(t, ReleaseAdtySiteInviteCommissions(time.Unix(now+7200, 0)))
				}
			}
			require.NoError(t, db.First(&row, row.Id).Error)
			assert.Equal(t, model.ReferralCommissionStatusAvailable, row.Status)
		})
	}
}

func TestPG18ReferralReversalPrefersUndeliveredCommission(t *testing.T) {
	for _, siteID := range []int{0, 22} {
		for _, status := range []string{model.AdtyWithdrawalStatusPending, model.AdtyWithdrawalStatusApproved} {
			for _, tc := range []struct {
				name, cause string
				capped      bool
			}{
				{"ordinary-refund", "settled_consume_refund", false},
				{"provider-full", "verified_provider_reversal", false},
				{"provider-capped", "verified_provider_reversal", true},
			} {
				cause := tc.cause
				t.Run(fmt.Sprintf("site%d/%s/%s", siteID, status, tc.name), func(t *testing.T) {
					db := openIsolatedServicePG18DB(t)
					r := seedReferralConsumeFixture(t, db, siteID)
					require.NoError(t, db.AutoMigrate(&model.Log{}))
					at := time.Now().Truncate(time.Hour).Unix()
					r.event(t, "direct:reversal-buckets", 100, at-7200)
					r.settle(t, at-3600)
					var commission model.ReferralCommission
					require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&commission).Error)
					require.Equal(t, "10", commission.CommissionAmount.String())
					if tc.capped {
						require.NoError(t, db.Model(&commission).Update("refundable_commission_usd", decimal.NewFromInt(2)).Error)
					}
					if siteID == 0 {
						require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", 3).Update("withdrawal_enabled", true).Error)
						_, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
							UserId: 11, Amount: decimal.NewFromInt(4), AccountType: model.ReferralWithdrawToBalance, IdempotencyKey: "bucket-convert",
						})
						require.NoError(t, err)
					} else {
						require.NoError(t, ConvertAdtySiteInviteCommission(11, int64(commission.Id), decimal.NewFromInt(4), "bucket-convert"))
					}
					// A real conversion has paid $4 into a commission-specific lot.
					// The other $6 is occupied by one cash withdrawal, without paying it.
					domain := model.AdtyWithdrawalDomainMainReferral
					itemStatus := model.ReferralWithdrawalItemStatusFrozen
					if siteID > 0 {
						domain, itemStatus = model.AdtyWithdrawalDomainSiteInvite, model.AdtySiteInviteWithdrawItemFrozen
					}
					withdrawal := model.AdtyWithdrawal{Domain: domain, SiteId: siteID, UserId: 11, AffiliateId: 3,
						RequestedUSD: decimal.NewFromInt(6), AmountUSD: decimal.NewFromInt(6), NetUSD: decimal.NewFromInt(6),
						Method: "usdt", Network: "BEP20", Rate: "1", PayoutAmount: "6.000000", Status: status}
					require.NoError(t, db.Create(&withdrawal).Error)
					withdrawal.Items = model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]{{
						Id: model.NextAdtyWithdrawalItemID(withdrawal.Id, nil), CommissionId: int64(commission.Id),
						AmountUSD: decimal.NewFromInt(6), Status: itemStatus,
					}}
					require.NoError(t, db.Model(&withdrawal).Update("items", withdrawal.Items).Error)
					if siteID == 0 {
						require.NoError(t, db.Model(&model.AdtyAccount{}).Where("domain = ? AND owner_id = ?", model.AdtyAccountDomainMainReferral, 3).
							Updates(map[string]any{"balance": decimal.Zero, "frozen_usd": decimal.NewFromInt(6)}).Error)
						require.NoError(t, db.Model(&commission).Update("status", model.ReferralCommissionStatusFrozen).Error)
					} else {
						require.NoError(t, db.Model(&commission).Update("frozen_usd", decimal.NewFromInt(6)).Error)
					}
					var convertedLot model.AdtyFundBatch
					require.NoError(t, db.Where("user_id = ? AND kind = ?", 11, model.AdtyFundBatchKindPrincipal).Take(&convertedLot).Error)
					require.EqualValues(t, 2_000_000, convertedLot.Remaining)
					var fundingBefore model.AdtySiteWallet
					if siteID > 0 {
						require.NoError(t, db.Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletEarnings).Take(&fundingBefore).Error)
						require.Equal(t, "996", fundingBefore.Balance.String())
						require.Equal(t, "6", fundingBefore.FrozenUSD.String())
					}

					applyByCause := func(tx *gorm.DB, locked *model.ReferralCommission) error {
						if siteID == 0 {
							account, err := lockReferralAccountTx(tx, locked.AffiliateId)
							if err != nil {
								return err
							}
							entry := model.ReferralCommissionLedger{CommissionId: locked.Id, Type: "commission_clawback_partial",
								RefType: model.ReferralSourceConsume, RefId: locked.SourceTradeNo, ExternalRefId: "bucket-claw:" + cause}
							if cause == "verified_provider_reversal" {
								return clawBackSettledCommissionByCauseTx(tx, account, locked, decimal.NewFromInt(4), locked.SourceTradeNo, model.ReferralReversalVerifiedProvider, entry)
							}
							return clawBackSettledCommissionByCauseTx(tx, account, locked, decimal.NewFromInt(4), locked.SourceTradeNo, model.ReferralReversalSettledConsumeRefund, entry)
						}
						// This is the legacy ratio-entry control: 40% of its original
						// $10 commission. No actual task/payment refund is recorded.
						legacy := &model.PaymentOrder{TradeNo: locked.SourceTradeNo, UserId: 12, SiteId: siteID,
							FaceUSD: decimal.NewFromInt(100), CreditQuota: 50_000_000, RefundQuota: 20_000_000}
						if cause == "verified_provider_reversal" {
							legacy.RefundQuota = 0
							return adtySiteInviteCommissionReversalTx(tx, legacy, model.ReferralReversalVerifiedProvider, decimal.NewFromInt(4))
						}
						return adtySiteInviteCommissionReversalTx(tx, legacy, model.ReferralReversalSettledConsumeRefund, decimal.Zero)
					}
					require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
						if siteID > 0 {
							var site model.AdtySite
							if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
								return err
							}
						}
						var users []model.User
						if err := model.AdtyLockForUpdate(tx).Where("id IN ?", []int{11, 12}).Order("id ASC").Find(&users).Error; err != nil {
							return err
						}
						var locked model.ReferralCommission
						if err := model.AdtyLockForUpdate(tx).First(&locked, commission.Id).Error; err != nil {
							return err
						}
						var withdrawals []model.AdtyWithdrawal
						if err := model.AdtyLockForUpdate(tx).Where("domain = ? AND user_id = ?", domain, 11).Order("id ASC").Find(&withdrawals).Error; err != nil {
							return err
						}
						return applyByCause(tx, &locked)
					}))

					wantQuota, wantHold, wantPending := int64(1_200_000), "3.6", "2.4"
					if cause == "verified_provider_reversal" {
						wantQuota, wantHold, wantPending = 2_000_000, "2", "4"
						if tc.capped {
							wantHold, wantPending = "4", "2"
						}
					}
					var inviter model.User
					require.NoError(t, db.First(&inviter, 11).Error)
					assert.EqualValues(t, wantQuota, inviter.Quota, "undelivered commission must absorb a provider reversal before converted balance")
					require.NoError(t, db.First(&convertedLot, convertedLot.Id).Error)
					assert.Equal(t, wantQuota, convertedLot.Remaining)
					require.NoError(t, db.First(&withdrawal, withdrawal.Id).Error)
					require.Len(t, withdrawal.Items, 1)
					assert.Equal(t, status, withdrawal.Status)
					if status == model.AdtyWithdrawalStatusApproved {
						assert.Equal(t, "6", withdrawal.AmountUSD.String(), "approved payout facts remain unchanged until reconciliation")
						assert.Equal(t, "6", withdrawal.Items[0].AmountUSD.String())
						if siteID == 0 {
							assert.Equal(t, wantPending, withdrawal.Items[0].PendingClawbackAmount.String())
						} else {
							assert.Equal(t, wantPending, withdrawal.Items[0].RefundUSD.String())
						}
					} else {
						assert.Equal(t, wantHold, withdrawal.AmountUSD.String())
						assert.Equal(t, wantHold, withdrawal.Items[0].AmountUSD.String())
					}
					var recoveryCount int64
					require.NoError(t, db.Model(&model.ReferralCommission{}).Where("program_kind = ?", model.ReferralProgramRecovery).Count(&recoveryCount).Error)
					assert.Zero(t, recoveryCount, "neither a live original lot nor an approved pending claw is an external recovery")
					if siteID == 0 {
						account, err := model.FindReferralCommissionAccount(db, 3)
						require.NoError(t, err)
						assert.True(t, account.AvailableAmount.IsZero())
						if status == model.AdtyWithdrawalStatusApproved {
							assert.Equal(t, "6", account.FrozenAmount.String())
						} else {
							assert.Equal(t, wantHold, account.FrozenAmount.String())
						}
					} else {
						require.NoError(t, db.First(&commission, commission.Id).Error)
						wantClawed := "4"
						if tc.capped {
							wantClawed = "2"
						}
						assert.Equal(t, wantClawed, commission.ClawedUSD.String())
						fundingAfter := model.AdtySiteWallet{}
						require.NoError(t, db.First(&fundingAfter, fundingBefore.Id).Error)
						wantFunding := "997.6"
						if cause == "verified_provider_reversal" {
							wantFunding = "996"
							assert.True(t, commission.ConvertedClawedUSD.IsZero())
						}
						assert.Equal(t, wantFunding, fundingAfter.Balance.String(), "only actual converted recovery credits the original funding wallet")
						if status == model.AdtyWithdrawalStatusApproved {
							assert.Equal(t, wantPending, commission.PendingPayoutClawUSD.String())
							assert.Equal(t, "6", fundingAfter.FrozenUSD.String())
							assert.True(t, commission.RecoveredUSD.IsZero(), "approved deferred amounts are not recovered cash")
						} else {
							assert.Equal(t, wantHold, fundingAfter.FrozenUSD.String())
						}
					}
				})
			}
		}
	}
}

func TestPG18ProviderReversalAndRefundShareOriginalCommissionAllowance(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	require.NoError(t, db.AutoMigrate(&model.Log{}))

	at := time.Now().Truncate(time.Hour).Unix()
	r.event(t, "direct:shared-reversal-allowance", 100, at-7200)
	r.settle(t, at-3600)

	var commission model.ReferralCommission
	require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&commission).Error)
	require.Equal(t, "10", commission.CommissionAmount.String())
	allowance := decimal.NewFromInt(2)
	require.NoError(t, db.Model(&commission).Update("refundable_commission_usd", allowance).Error)

	var spend model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.Where("operation_key = ?", "direct:shared-reversal-allowance").Take(&spend).Error)
	require.EqualValues(t, 50_000_000, spend.Quota)
	before, err := model.FindReferralCommissionAccount(db, 3)
	require.NoError(t, err)

	var trade string
	var externalWant, externalApplied decimal.Decimal
	err = db.Transaction(func(tx *gorm.DB) error {
		var lockedSpend model.AdtyOperatingPrincipalEvent
		if err := model.AdtyLockForUpdate(tx).First(&lockedSpend, spend.Id).Error; err != nil {
			return err
		}
		var err error
		trade, externalWant, err = reverseReferralSpendAccountingTx(tx, lockedSpend,
			model.ReferralReversalVerifiedProvider, 20_000_000)
		if err != nil {
			return err
		}
		var lockedCommission model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).First(&lockedCommission, commission.Id).Error; err != nil {
			return err
		}
		account, err := lockReferralAccountTx(tx, lockedCommission.AffiliateId)
		if err != nil {
			return err
		}
		entry := model.ReferralCommissionLedger{CommissionId: lockedCommission.Id,
			Type: "commission_clawback_partial", RefType: model.ReferralSourceConsume,
			RefId: trade, ExternalRefId: "provider-reversal:shared-allowance"}
		if err := clawBackSettledCommissionByCauseTx(tx, account, &lockedCommission, externalWant,
			trade, model.ReferralReversalVerifiedProvider, entry); err != nil {
			return err
		}
		fresh, err := model.FindReferralCommissionAccount(tx, account.AffiliateId)
		if err != nil {
			return err
		}
		externalApplied = before.AvailableAmount.Sub(fresh.AvailableAmount)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, "4", externalWant.String(), "the original spend basis determines provider responsibility")
	assert.Equal(t, allowance.String(), externalApplied.String(), "provider reversal must consume only the remaining original commission allowance")

	var realWant decimal.Decimal
	var realApplied decimal.Decimal
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		_, realWant, err = reverseReferralSpendTx(tx,
			model.AdtyOperatingPrincipalEvent{UserId: 12, SiteId: 0}, spend.OperationKey, 10_000_000)
		if err != nil {
			return err
		}
		var rows []model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", commission.Id).Order("id ASC").Find(&rows).Error; err != nil {
			return err
		}
		batch := referralConsumeBatch{byTrade: map[string]decimal.Decimal{trade: realWant}}
		clawback, err := batch.reversePostedCommissionsTx(tx, rows, allowance)
		if err != nil {
			return err
		}
		realApplied = clawback.Abs()
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, "2", realWant.String(), "the later genuine refund keeps its own original basis")
	assert.True(t, realApplied.IsZero(), "the provider reversal and genuine refund cannot consume the same allowance twice")
	assert.True(t, externalApplied.Add(realApplied).LessThanOrEqual(allowance))

	require.NoError(t, db.First(&spend, spend.Id).Error)
	var basis referralSpendBasis
	require.NoError(t, common.UnmarshalJsonStr(spend.Metadata, &basis))
	assert.EqualValues(t, 20_000_000, basis.ExternalReversed)
	assert.EqualValues(t, 10_000_000, basis.Returned)
	final, err := model.FindReferralCommissionAccount(db, 3)
	require.NoError(t, err)
	assert.Equal(t, before.AvailableAmount.Sub(allowance).String(), final.AvailableAmount.String())
}

func TestPG18ProviderReversalKeepsOffsetResponsibility(t *testing.T) {
	for _, siteID := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", siteID), func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			r := seedReferralConsumeFixture(t, db, siteID)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if siteID == 0 {
					_, _, err := applyMainReferralCrossBucketOffsetTx(tx, 3, 99, decimal.NewFromInt(-10))
					return err
				}
				_, _, err := applySiteInviteCrossBucketOffsetTx(tx, siteID, 11, 99, decimal.NewFromInt(-10))
				return err
			}))
			at := time.Now().Truncate(time.Hour).Unix()
			r.event(t, "direct:provider-offset-responsibility", 100, at-7200)
			r.settle(t, at-3600)
			var original model.ReferralCommission
			require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&original).Error)
			require.Equal(t, "10", original.OffsetAppliedUSD.String(), "the original commission repaid an older invitee's debt")
			require.NotNil(t, original.RefundableCommissionUSD)
			require.Equal(t, "10", original.RefundableCommissionUSD.String())
			pendingDebt := func() decimal.Decimal {
				t.Helper()
				if siteID == 0 {
					value, err := adtyMainReferralPendingNegativeTx(db, 3, false)
					require.NoError(t, err)
					return value
				}
				value, err := adtySiteInvitePendingNegativeTx(db, siteID, 11, false)
				require.NoError(t, err)
				return value
			}
			require.True(t, pendingDebt().IsZero())
			err := db.Transaction(func(tx *gorm.DB) error {
				var row model.ReferralCommission
				if err := model.AdtyLockForUpdate(tx).First(&row, original.Id).Error; err != nil {
					return err
				}
				if siteID > 0 {
					return adtySiteInviteCommissionReversalTx(tx, &model.PaymentOrder{
						TradeNo: row.SourceTradeNo, UserId: row.InviteeUserId, SiteId: siteID,
						FaceUSD: decimal.NewFromInt(100), CreditQuota: 50_000_000,
					}, model.ReferralReversalVerifiedProvider, decimal.NewFromInt(4))
				}
				account, err := lockReferralAccountTx(tx, row.AffiliateId)
				if err != nil {
					return err
				}
				return clawBackSettledCommissionByCauseTx(tx, account, &row, decimal.NewFromInt(4),
					row.SourceTradeNo, model.ReferralReversalVerifiedProvider, model.ReferralCommissionLedger{
						CommissionId: row.Id, Type: "commission_clawback_partial", RefType: model.ReferralSourceConsume,
						RefId: row.SourceTradeNo, ExternalRefId: "provider-offset-responsibility",
					})
			})
			require.NoError(t, err)
			assert.Equal(t, "4", pendingDebt().String(), "reversing debt repayment must retain the same promoter's liability")
			require.NoError(t, db.First(&original, original.Id).Error)
			require.NotNil(t, original.RefundableCommissionUSD)
			assert.Equal(t, "6", original.RefundableCommissionUSD.String())
			var recoveries int64
			require.NoError(t, db.Model(&model.ReferralCommission{}).Where("program_kind = ?", model.ReferralProgramRecovery).Count(&recoveries).Error)
			assert.Zero(t, recoveries, "restored offset responsibility must not also become external cash recovery")
			r.event(t, "legacy:offset-after-provider", -100, at)
			r.settle(t, at+3600)
			assert.Equal(t, "10", pendingDebt().String(), "the remaining six dollars is still reversible exactly once")
			var ordinary decimal.Decimal
			ownerKey := "mref:3:12"
			if siteID > 0 {
				ownerKey = fmt.Sprintf("sinv:%d:11:12", siteID)
			}
			require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", ownerKey).
				Select("COALESCE(SUM(total_negative_usd),0)").Scan(&ordinary).Error)
			assert.Equal(t, "10", ordinary.String(), "restored debt and the later refund must share the same cumulative debt cap")
			require.NoError(t, db.First(&original, original.Id).Error)
			require.NotNil(t, original.ExternalReversal.Data)
			assert.Equal(t, "4", original.ExternalReversal.Data.DebtUSD.String())
		})
	}
}

func TestPG18ProviderReversalPrefersAvailableCommission(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	at := time.Now().Truncate(time.Hour).Unix()
	r.event(t, "direct:available-before-converted", 100, at-7200)
	r.settle(t, at-3600)
	require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", 3).Update("withdrawal_enabled", true).Error)
	_, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: 11, Amount: decimal.NewFromInt(4), AccountType: model.ReferralWithdrawToBalance, IdempotencyKey: "available-before-converted",
	})
	require.NoError(t, err)
	var row model.ReferralCommission
	require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&row).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		account, err := lockReferralAccountTx(tx, row.AffiliateId)
		if err != nil {
			return err
		}
		return clawBackSettledCommissionByCauseTx(tx, account, &row, decimal.NewFromInt(4), row.SourceTradeNo,
			model.ReferralReversalVerifiedProvider, model.ReferralCommissionLedger{CommissionId: row.Id,
				Type: "commission_clawback_partial", RefType: model.ReferralSourceConsume, RefId: row.SourceTradeNo,
				ExternalRefId: "provider:available-before-converted"})
	}))
	var user model.User
	require.NoError(t, db.First(&user, 11).Error)
	assert.EqualValues(t, 2_000_000, user.Quota, "available commission covers the reversal before delivered balance")
	account, err := model.FindReferralCommissionAccount(db, 3)
	require.NoError(t, err)
	assert.Equal(t, "2", account.AvailableAmount.String())
	// One source commission may cover several original consumption events in
	// the same Root action. Reusing its locked object must not restore old book.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		account, err := lockReferralAccountTx(tx, row.AffiliateId)
		if err != nil {
			return err
		}
		return clawBackSettledCommissionByCauseTx(tx, account, &row, decimal.NewFromInt(2), row.SourceTradeNo,
			model.ReferralReversalVerifiedProvider, model.ReferralCommissionLedger{CommissionId: row.Id,
				Type: "commission_clawback_partial", RefType: model.ReferralSourceConsume, RefId: row.SourceTradeNo,
				ExternalRefId: "provider:available-before-converted-next"})
	}))
	require.NoError(t, db.First(&row, row.Id).Error)
	assert.Equal(t, "4", row.CommissionAmount.String())
	assert.Equal(t, "4", referralRefundCap([]model.ReferralCommission{row}, 0).String())
}

func TestPG18ProviderReversalReducesUnreleasedMainCommission(t *testing.T) {
	for _, riskHeld := range []bool{false, true} {
		t.Run(fmt.Sprintf("riskHeld%t", riskHeld), func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			r := seedReferralConsumeFixture(t, db, 0)
			require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.freeze_days": "7"}))
			if riskHeld {
				require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", 3).Update("settlement_enabled", false).Error)
			}
			at := time.Now().Truncate(time.Hour).Unix()
			r.event(t, "direct:unreleased-provider", 100, at-7200)
			r.settle(t, at-3600)
			var row model.ReferralCommission
			require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&row).Error)
			expectedStatus := model.ReferralCommissionStatusPending
			if riskHeld {
				expectedStatus = model.ReferralCommissionStatusRiskHeld
			}
			require.Equal(t, expectedStatus, row.Status)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				account, err := lockReferralAccountTx(tx, row.AffiliateId)
				if err != nil {
					return err
				}
				return clawBackSettledCommissionByCauseTx(tx, account, &row, decimal.NewFromInt(4), row.SourceTradeNo,
					model.ReferralReversalVerifiedProvider, model.ReferralCommissionLedger{CommissionId: row.Id,
						Type: "commission_clawback_partial", RefType: model.ReferralSourceConsume, RefId: row.SourceTradeNo,
						ExternalRefId: "provider:unreleased"})
			}))
			require.NoError(t, db.First(&row, row.Id).Error)
			assert.Equal(t, "6", row.CommissionAmount.String())
			assert.Equal(t, expectedStatus, row.Status)
			account, err := model.FindReferralCommissionAccount(db, 3)
			require.NoError(t, err)
			assert.Equal(t, "6", account.PendingAmount.String())
			assert.True(t, account.AvailableAmount.IsZero())
		})
	}
}

func TestPG18UnlinkedRefundAndProviderReversalShareLiability(t *testing.T) {
	for _, siteID := range []int{0, 22} {
		for _, providerFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("site%d/providerFirst%t", siteID, providerFirst), func(t *testing.T) {
				db := openIsolatedServicePG18DB(t)
				r := seedReferralConsumeFixture(t, db, siteID)
				require.NoError(t, db.AutoMigrate(&model.Log{}))
				at := time.Now().Truncate(time.Hour).Unix()
				r.event(t, "direct:unlinked-provider-liability", 100, at-7200)
				r.settle(t, at-3600)
				var original model.ReferralCommission
				require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&original).Error)
				if siteID == 0 {
					require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", 3).Update("withdrawal_enabled", true).Error)
					_, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{UserId: 11, Amount: decimal.NewFromInt(10),
						AccountType: model.ReferralWithdrawToBalance, IdempotencyKey: "unlinked-provider-convert"})
					require.NoError(t, err)
				} else {
					require.NoError(t, ConvertAdtySiteInviteCommission(11, int64(original.Id), decimal.NewFromInt(10), "unlinked-provider-convert"))
				}
				provider := func(want int64) {
					t.Helper()
					require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
						var row model.ReferralCommission
						if err := model.AdtyLockForUpdate(tx).First(&row, original.Id).Error; err != nil {
							return err
						}
						if siteID > 0 {
							return adtySiteInviteCommissionReversalTx(tx, &model.PaymentOrder{TradeNo: row.SourceTradeNo,
								UserId: 12, SiteId: siteID, CreditQuota: 50_000_000}, model.ReferralReversalVerifiedProvider, decimal.NewFromInt(want))
						}
						account, err := lockReferralAccountTx(tx, row.AffiliateId)
						if err != nil {
							return err
						}
						return clawBackSettledCommissionByCauseTx(tx, account, &row, decimal.NewFromInt(want), row.SourceTradeNo,
							model.ReferralReversalVerifiedProvider, model.ReferralCommissionLedger{CommissionId: row.Id,
								Type: "commission_clawback_partial", RefType: model.ReferralSourceConsume,
								RefId: row.SourceTradeNo, ExternalRefId: fmt.Sprintf("provider-unlinked:%d", want)})
					}))
				}
				if providerFirst {
					provider(4)
					r.event(t, "legacy:unlinked-refund", -100, at)
				} else {
					r.event(t, "legacy:unlinked-refund", -40, at)
				}
				r.settle(t, at+3600)
				if !providerFirst {
					provider(10)
				}
				r.settle(t, at+3600)
				require.NoError(t, db.First(&original, original.Id).Error)
				require.NotNil(t, original.ExternalReversal.Data)
				var ordinary decimal.Decimal
				require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&ordinary).Error)
				assert.Equal(t, "10", ordinary.Add(original.ExternalReversal.Data.TotalUSD).String(), "the two causes share one original $10 responsibility")
				wantOrdinary, wantExternal := "4", "6"
				if providerFirst {
					wantOrdinary, wantExternal = "6", "4"
				}
				assert.Equal(t, wantOrdinary, ordinary.String())
				assert.Equal(t, wantExternal, original.ExternalReversal.Data.TotalUSD.String())
			})
		}
	}
}

func TestPG18ReferralExternalReversalFactsMigrateExistingCommissions(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	at := time.Now().Truncate(time.Hour).Unix()
	r.event(t, "direct:pre-external-schema", 100, at-7200)
	r.settle(t, at-3600)
	var original model.ReferralCommission
	require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&original).Error)
	require.NoError(t, db.Migrator().DropColumn(&model.ReferralCommission{}, "ExternalReversal"))
	for range 2 {
		require.NoError(t, db.AutoMigrate(&model.ReferralCommission{}))
	}
	var migrated model.ReferralCommission
	require.NoError(t, db.First(&migrated, original.Id).Error)
	assert.Equal(t, original.SourceTradeNo, migrated.SourceTradeNo)
	assert.Equal(t, "10", migrated.CommissionAmount.String())
	require.NotNil(t, migrated.RefundableCommissionUSD)
	assert.Equal(t, "10", migrated.RefundableCommissionUSD.String())
	assert.Nil(t, migrated.ExternalReversal.Data, "historical rows must not acquire invented external responsibility")
	assert.Equal(t, "10", referralRefundCap([]model.ReferralCommission{migrated}, 0).String())
}

func TestPG18ProviderReversalAfterApprovedWithdrawalReleaseKeepsRemainingLiability(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	at := time.Now().Truncate(time.Hour).Unix()
	const operation = "direct:approved-provider-release"
	r.event(t, operation, 100, at-7200)
	r.settle(t, at-3600)
	var row model.ReferralCommission
	require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&row).Error)
	w := model.AdtyWithdrawal{Domain: model.AdtyWithdrawalDomainMainReferral, UserId: 11, AffiliateId: 3,
		RequestedUSD: decimal.NewFromInt(10), AmountUSD: decimal.NewFromInt(10), NetUSD: decimal.NewFromInt(10),
		Method: "usdt", Network: "BEP20", Rate: "1", PayoutAmount: "10.000000", Status: model.AdtyWithdrawalStatusApproved}
	require.NoError(t, db.Create(&w).Error)
	w.Items = model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]{{Id: model.NextAdtyWithdrawalItemID(w.Id, nil),
		CommissionId: int64(row.Id), AmountUSD: decimal.NewFromInt(10), Status: model.ReferralWithdrawalItemStatusFrozen}}
	require.NoError(t, db.Model(&w).Update("items", w.Items).Error)
	require.NoError(t, db.Model(&model.AdtyAccount{}).Where("domain = ? AND owner_id = ?", model.AdtyAccountDomainMainReferral, 3).
		Updates(map[string]any{"balance": decimal.Zero, "frozen_usd": decimal.NewFromInt(10)}).Error)
	require.NoError(t, db.Model(&row).Update("status", model.ReferralCommissionStatusFrozen).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := model.AdtyLockForUpdate(tx).First(&row, row.Id).Error; err != nil {
			return err
		}
		account, err := lockReferralAccountTx(tx, row.AffiliateId)
		if err != nil {
			return err
		}
		return clawBackSettledCommissionByCauseTx(tx, account, &row, decimal.NewFromInt(4), row.SourceTradeNo,
			model.ReferralReversalVerifiedProvider, model.ReferralCommissionLedger{CommissionId: row.Id,
				Type: "commission_clawback_partial", RefType: model.ReferralSourceConsume, RefId: row.SourceTradeNo,
				ExternalRefId: "provider:approved-release"})
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		withdrawal := w.ToReferralWithdrawal()
		return Referral.releaseWithdrawalTx(tx, &withdrawal, model.ReferralWithdrawalStatusRejected, 1, "confirmed unpaid", at)
	}))
	require.NoError(t, db.First(&row, row.Id).Error)
	assert.Equal(t, "6", row.CommissionAmount.String())
	assert.Equal(t, "6", referralRefundCap([]model.ReferralCommission{row}, 0).String(), "the delayed cash deduction must not consume the economic cap twice")
	r.event(t, "refund:approved-provider-release", -100, at)
	require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "refund:approved-provider-release").
		Update("metadata", `{"sources":{"direct:approved-provider-release":50000000}}`).Error)
	r.settle(t, at+3600)
	debt, err := adtyMainReferralPendingNegativeTx(db, 3, false)
	require.NoError(t, err)
	assert.Equal(t, "6", debt.String(), "the original source still owes its remaining six dollars")
}

func TestPG18ProviderReversalAfterAnotherRefundConsumesItsHold(t *testing.T) {
	for _, siteID := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", siteID), func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			r := seedReferralConsumeFixture(t, db, siteID)
			require.NoError(t, db.AutoMigrate(&model.Log{}))
			at := time.Now().Truncate(time.Hour).Unix()
			r.event(t, "direct:borrower-b", 100, at-10800)
			r.settle(t, at-7200)
			var b model.ReferralCommission
			require.NoError(t, db.Where("invitee_user_id = ?", 12).Take(&b).Error)
			if siteID == 0 {
				require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", 3).Update("withdrawal_enabled", true).Error)
				_, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{UserId: 11, Amount: decimal.NewFromInt(10),
					AccountType: model.ReferralWithdrawToBalance, IdempotencyKey: "borrower-b-convert"})
				require.NoError(t, err)
				require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.freeze_days": "7"}))
			} else {
				require.NoError(t, ConvertAdtySiteInviteCommission(11, int64(b.Id), decimal.NewFromInt(10), "borrower-b-convert"))
				require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", siteID).Update("observation_days", 7).Error)
			}
			r.event(t, "direct:collateral-a", 100, at-7000)
			r.settle(t, at-3600)
			var a model.ReferralCommission
			require.NoError(t, db.Where("invitee_user_id = ? AND id <> ?", 12, b.Id).Take(&a).Error)
			r.event(t, "refund:borrower-b", -100, at)
			require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "refund:borrower-b").
				Update("metadata", `{"sources":{"direct:borrower-b":50000000}}`).Error)
			r.settle(t, at+3600)
			require.NoError(t, db.First(&a, a.Id).Error)
			require.Equal(t, model.ReferralCommissionStatusClawedBack, a.Status)
			require.NotNil(t, a.RefundableCommissionUSD)
			require.Equal(t, "10", a.RefundableCommissionUSD.String(), "A's hold paid B's refund, not A's own responsibility")
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if siteID > 0 {
					return adtySiteInviteCommissionReversalTx(tx, &model.PaymentOrder{TradeNo: a.SourceTradeNo,
						UserId: 12, SiteId: siteID, CreditQuota: 50_000_000}, model.ReferralReversalVerifiedProvider, decimal.NewFromInt(10))
				}
				account, err := lockReferralAccountTx(tx, a.AffiliateId)
				if err != nil {
					return err
				}
				return clawBackSettledCommissionByCauseTx(tx, account, &a, decimal.NewFromInt(10), a.SourceTradeNo,
					model.ReferralReversalVerifiedProvider, model.ReferralCommissionLedger{CommissionId: a.Id,
						Type: "commission_clawback_partial", RefType: model.ReferralSourceConsume,
						RefId: a.SourceTradeNo, ExternalRefId: "provider:collateral-a"})
			}))
			var debt decimal.Decimal
			var err error
			if siteID == 0 {
				debt, err = adtyMainReferralPendingNegativeTx(db, 3, false)
			} else {
				debt, err = adtySiteInvitePendingNegativeTx(db, siteID, 11, false)
			}
			require.NoError(t, err)
			assert.Equal(t, "10", debt.String(), "A's still-live source responsibility must survive lending its hold to B")
			require.NoError(t, db.First(&a, a.Id).Error)
			assert.True(t, a.RefundableCommissionUSD.IsZero())
		})
	}
}
