package model

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdtyExternalReversalInputAndOriginalPrincipalTarget(t *testing.T) {
	input := AdtyExternalReversalInput{TradeNo: " pay-1 ", ExternalEventID: " event-1 ",
		CumulativeExternalAmount: " 40.00000000 ", ExternalCurrency: " usd ", Proof: " gateway evidence ",
		Reason: " verified bank reversal ", IdempotencyKey: " root-key ", Actor: AdtyRefundActor{OperatorID: 7}}
	normalized, err := NormalizeAdtyExternalReversalInput(input)
	require.NoError(t, err)
	assert.Equal(t, "pay-1", normalized.TradeNo)
	assert.Equal(t, "40", normalized.CumulativeExternalAmount)
	assert.Equal(t, "USD", normalized.ExternalCurrency)
	assert.Equal(t, "gateway evidence", normalized.Proof)
	assert.Equal(t, "root-key", normalized.IdempotencyKey)
	assert.Equal(t, 7, normalized.Actor.OperatorID)
	for name, value := range map[string]string{"zero": "0", "negative": "-1", "exponent": "1e999999999", "precision": "0.000000001", "huge": strings.Repeat("9", 100)} {
		t.Run(name, func(t *testing.T) {
			invalid := input
			invalid.CumulativeExternalAmount = value
			_, err := NormalizeAdtyExternalReversalInput(invalid)
			assert.ErrorIs(t, err, ErrAdtyExternalReversalInvalid)
		})
	}
	for _, edit := range []func(*AdtyExternalReversalInput){
		func(v *AdtyExternalReversalInput) { v.TradeNo = "" },
		func(v *AdtyExternalReversalInput) { v.ExternalEventID = "" },
		func(v *AdtyExternalReversalInput) { v.Proof = "" },
		func(v *AdtyExternalReversalInput) { v.Reason = "" },
		func(v *AdtyExternalReversalInput) { v.IdempotencyKey = strings.Repeat("k", 65) },
		func(v *AdtyExternalReversalInput) { v.ExternalCurrency = "U SD" },
		func(v *AdtyExternalReversalInput) { v.OrphanID = -1 },
	} {
		invalid := input
		edit(&invalid)
		_, err := NormalizeAdtyExternalReversalInput(invalid)
		assert.ErrorIs(t, err, ErrAdtyExternalReversalInvalid)
	}
	order := PaymentOrder{TradeNo: "pay-1", Status: common.TopUpStatusSuccess, Business: AdtyBusinessWalletTopup,
		Provider: PaymentProviderAdtyEpay, FaceUSD: decimal.NewFromInt(100), CreditQuota: 55_000_000, PaidAmount: decimal.NewFromInt(300), PaidCurrency: "CNY"}
	for _, tc := range []struct {
		amount string
		quota  int64
	}{{"1", 166666}, {"10", 1666666}, {"40", 6666666}, {"300", 50000000}} {
		target, err := AdtyExternalReversalPrincipalTarget(&order, decimal.RequireFromString(tc.amount))
		require.NoError(t, err)
		assert.Equal(t, tc.quota, target, "original payment amount and original face determine the cumulative floor")
	}
	for _, edit := range []func(*PaymentOrder){
		func(v *PaymentOrder) { v.PaidAmount = decimal.Zero },
		func(v *PaymentOrder) { v.PaidCurrency = "" },
		func(v *PaymentOrder) { v.Provider = "voucher" },
		func(v *PaymentOrder) { v.Status = common.TopUpStatusPending },
		func(v *PaymentOrder) { v.Business = AdtyBusinessOwnerMarginTopup },
	} {
		invalid := order
		edit(&invalid)
		_, err := AdtyExternalReversalPrincipalTarget(&invalid, decimal.NewFromInt(40))
		assert.ErrorIs(t, err, ErrAdtyExternalReversalInvalid)
	}
	_, err = AdtyExternalReversalPrincipalTarget(&order, decimal.NewFromInt(301))
	assert.ErrorIs(t, err, ErrAdtyExternalReversalInvalid)
}

func TestPG18ExternalReversalAdjustmentMigrationPreservesOrdinaryRows(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not configured")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.NoError(t, db.AutoMigrate(&AdtyFinancialAdjustment{}))
	legacy := AdtyFinancialAdjustment{UserId: 9, Mode: "add", Direction: "increase", DeltaQuota: 17,
		IdempotencyKey: "ordinary-legacy", FundingSource: AdtyAdjustSourcePlatform}
	require.NoError(t, db.Create(&legacy).Error)
	require.NoError(t, db.Migrator().DropColumn(&AdtyFinancialAdjustment{}, "ExternalEvidenceKey"))
	require.NoError(t, db.Migrator().DropColumn(&AdtyFinancialAdjustment{}, "ReversalDetails"))
	for range 2 {
		require.NoError(t, db.AutoMigrate(&AdtyFinancialAdjustment{}))
	}
	var saved AdtyFinancialAdjustment
	require.NoError(t, db.First(&saved, legacy.Id).Error)
	assert.Equal(t, int64(17), saved.DeltaQuota)
	assert.Nil(t, saved.ExternalEvidenceKey)
	assert.Nil(t, saved.ReversalDetails.Data)
	other := legacy
	other.Id, other.IdempotencyKey = 0, "ordinary-new"
	require.NoError(t, db.Create(&other).Error, "multiple ordinary adjustments keep NULL evidence identities")
	evidence := "one-provider-event"
	external := AdtyFinancialAdjustment{UserId: 9, Mode: "subtract", Direction: "decrease", IdempotencyKey: "external-first",
		FundingSource: AdtyAdjustSourceExternalReversal, ExternalEvidenceKey: &evidence,
		ReversalDetails: AdtyJSONObject[AdtyExternalReversalDetails]{Data: &AdtyExternalReversalDetails{Version: 1, CumulativePrincipalQuota: 100}}}
	require.NoError(t, db.Create(&external).Error)
	external.Id, external.IdempotencyKey = 0, "external-alias-key"
	assert.Error(t, db.Create(&external).Error, "one evidence identity cannot be applied twice under another key")
}

func TestPG18ExternalReversalEvidenceAndCumulativeBaseline(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not configured")
	}
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.AutoMigrate(&PaymentOrder{}, &AdtyFinancialAdjustment{}))
	order := PaymentOrder{TradeNo: "external-evidence-original", UserId: 11, Business: AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, Provider: PaymentProviderAdtyEpay, ProviderMerchantId: "original-merchant",
		FaceUSD: decimal.NewFromInt(100), CreditQuota: 55_000_000, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD",
		RefundQuota: 10_000_000}
	require.NoError(t, db.Create(&order).Error)
	input := AdtyExternalReversalInput{TradeNo: order.TradeNo, ExternalEventID: "gateway-cumulative-40", CumulativeExternalAmount: "40",
		ExternalCurrency: "USD", Proof: "verified original payment evidence", Reason: "original merchant reversal", IdempotencyKey: "apply-40",
		Actor: AdtyRefundActor{OperatorID: 1, Role: common.RoleRootUser}}
	apply := func(request AdtyExternalReversalInput) (*AdtyFinancialAdjustment, bool, error) {
		t.Helper()
		var result *AdtyFinancialAdjustment
		var replay bool
		err := db.Transaction(func(tx *gorm.DB) error {
			var locked PaymentOrder
			if err := lockForUpdate(tx).First(&locked, order.Id).Error; err != nil {
				return err
			}
			var err error
			result, replay, err = PrepareAdtyExternalReversalTx(tx, &locked, request)
			return err
		})
		return result, replay, err
	}
	first, replay, err := apply(input)
	require.NoError(t, err)
	assert.False(t, replay)
	require.NotNil(t, first.ReversalDetails.Data)
	assert.EqualValues(t, 10_000_000, first.ReversalDetails.Data.PriorPrincipalQuota)
	assert.EqualValues(t, 20_000_000, first.ReversalDetails.Data.CumulativePrincipalQuota, "the old $20 handled baseline is not handled again")
	alias := input
	alias.IdempotencyKey = "different-key-same-evidence"
	repeated, replay, err := apply(alias)
	require.NoError(t, err)
	assert.True(t, replay)
	assert.Equal(t, first.Id, repeated.Id)
	otherEvent := input
	otherEvent.ExternalEventID, otherEvent.IdempotencyKey, otherEvent.CumulativeExternalAmount = "gateway-cumulative-60", "apply-60", "60"
	other, replay, err := apply(otherEvent)
	require.NoError(t, err)
	assert.False(t, replay)
	require.NotNil(t, other)
	assert.EqualValues(t, 30_000_000, other.ReversalDetails.Data.CumulativePrincipalQuota)
	wrongKey := input
	wrongKey.IdempotencyKey = otherEvent.IdempotencyKey
	_, _, err = apply(wrongKey)
	assert.ErrorIs(t, err, ErrAdtyIdempotencyConflict, "a key already bound to another event cannot alias an old replay")
	for _, edit := range []func(*AdtyExternalReversalInput){
		func(v *AdtyExternalReversalInput) { v.CumulativeExternalAmount = "60" },
		func(v *AdtyExternalReversalInput) { v.Reason = "changed reason" },
		func(v *AdtyExternalReversalInput) { v.Proof = "changed proof" },
	} {
		changed := input
		edit(&changed)
		_, _, err := apply(changed)
		assert.ErrorIs(t, err, ErrAdtyIdempotencyConflict)
	}
	zeroDeltaOrder := PaymentOrder{TradeNo: "external-evidence-zero-delta", UserId: 12, Business: AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, Provider: PaymentProviderAdtyEpay, ProviderMerchantId: "original-merchant",
		FaceUSD: decimal.NewFromInt(100), CreditQuota: 50_000_000, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD",
		RefundQuota: 10_000_000}
	require.NoError(t, db.Create(&zeroDeltaOrder).Error)
	zeroDeltaRequest := AdtyExternalReversalInput{TradeNo: zeroDeltaOrder.TradeNo, ExternalEventID: "gateway-cumulative-20",
		CumulativeExternalAmount: "20", ExternalCurrency: "USD", Proof: "verified evidence", Reason: "verified cumulative event",
		IdempotencyKey: "zero-delta-evidence", Actor: input.Actor}
	var zeroDelta *AdtyFinancialAdjustment
	var zeroReplay bool
	err = db.Transaction(func(tx *gorm.DB) error {
		var locked PaymentOrder
		if err := lockForUpdate(tx).First(&locked, zeroDeltaOrder.Id).Error; err != nil {
			return err
		}
		var err error
		zeroDelta, zeroReplay, err = PrepareAdtyExternalReversalTx(tx, &locked, zeroDeltaRequest)
		return err
	})
	require.NoError(t, err)
	assert.False(t, zeroReplay)
	assert.Zero(t, zeroDelta.DeltaQuota)
	assert.EqualValues(t, 10_000_000, zeroDelta.ReversalDetails.Data.PriorPrincipalQuota)
	assert.EqualValues(t, 10_000_000, zeroDelta.ReversalDetails.Data.CumulativePrincipalQuota)
	var zeroCount int64
	require.NoError(t, db.Model(&AdtyFinancialAdjustment{}).Where("order_ref = ? AND funding_source = ? AND delta_quota = 0", zeroDeltaOrder.TradeNo, AdtyAdjustSourceExternalReversal).Count(&zeroCount).Error)
	assert.EqualValues(t, 1, zeroCount, "a verified cumulative fact persists even before another quota unit becomes due")
	decreased := input
	decreased.IdempotencyKey, decreased.ExternalEventID, decreased.CumulativeExternalAmount = "apply-30", "gateway-cumulative-30", "30"
	_, _, err = apply(decreased)
	assert.ErrorIs(t, err, ErrAdtyExternalReversalInvalid)
	wrongCurrency := input
	wrongCurrency.IdempotencyKey, wrongCurrency.ExternalEventID, wrongCurrency.ExternalCurrency = "wrong-currency", "wrong-currency", "CNY"
	_, _, err = apply(wrongCurrency)
	assert.ErrorIs(t, err, ErrAdtyExternalReversalInvalid)
	final := input
	final.IdempotencyKey, final.ExternalEventID, final.CumulativeExternalAmount = "apply-100", "gateway-cumulative-100", "100"
	last, replay, err := apply(final)
	require.NoError(t, err)
	assert.False(t, replay)
	assert.EqualValues(t, 30_000_000, last.ReversalDetails.Data.PriorPrincipalQuota)
	assert.EqualValues(t, 50_000_000, last.ReversalDetails.Data.CumulativePrincipalQuota)
	var count int64
	require.NoError(t, db.Model(&AdtyFinancialAdjustment{}).Where("order_ref = ?", order.TradeNo).Count(&count).Error)
	assert.EqualValues(t, 3, count, "replays and rejected facts cannot add another adjustment")
	var original PaymentOrder
	require.NoError(t, db.First(&original, order.Id).Error)
	assert.Equal(t, common.TopUpStatusSuccess, original.Status)
	assert.EqualValues(t, 10_000_000, original.RefundQuota, "formal external accounting does not rewrite the retired customer-refund contract")
}

func TestPG18ExternalReversalAttributesConsumedSourceAndReclaimsOnlyFreeQuota(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not configured")
	}
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.AutoMigrate(&PaymentOrder{}, &AdtyFundBatch{}, &AdtyFundAllocation{}))
	const userID = 44
	const tradeNo = "external-source-original"
	require.NoError(t, CreateAdtyFundBatchesTx(db, userID, tradeNo, 100, 0))
	var batch AdtyFundBatch
	require.NoError(t, db.Where("owner_type = ? AND owner_id = ? AND source = ? AND kind = ?", AdtyBalanceOwnerUser, userID, tradeNo, AdtyFundBatchKindPrincipal).First(&batch).Error)
	// Thirty quota were already spent, twenty remain held by an in-flight
	// operation, and fifty are free. Personal allocations use Settled as the
	// consumed amount; the unsent reservation remains in Remaining.
	require.NoError(t, db.Model(&AdtyFundBatch{}).Where("id = ?", batch.Id).Update("remaining", 70).Error)
	require.NoError(t, db.Create(&[]AdtyFundAllocation{
		{OwnerType: AdtyBalanceOwnerUser, OwnerId: userID, UserId: userID, BatchId: batch.Id, OperationId: "consumed-original", Held: 30, Settled: 30},
		{OwnerType: AdtyBalanceOwnerUser, OwnerId: userID, UserId: userID, BatchId: batch.Id, OperationId: "in-flight-original", Held: 20, Settled: 0},
	}).Error)

	var shares []AdtyExternalAttributedShare
	var attributed, inFlight int64
	var reclaimed []AdtyExternalReversalBatchShare
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		// Match the service lock order: reclaim the source lot before locking
		// its allocation rows for attribution.
		reclaimed, err = ReclaimAdtyExternalReversalLotsTx(tx, userID, tradeNo, 60, 0)
		if err != nil {
			return err
		}
		shares, attributed, inFlight, err = AttributeAdtyExternalReversalSourcesTx(tx, AdtyBalanceOwnerUser, int64(userID), userID, tradeNo, 40)
		return err
	}))
	require.Len(t, reclaimed, 1)
	assert.EqualValues(t, 50, reclaimed[0].Taken, "only the original source's free quota is reclaimed")
	assert.EqualValues(t, 20, reclaimed[0].Held)
	require.Len(t, shares, 1)
	assert.EqualValues(t, 30, shares[0].AttributedQuota, "only the proven original consumed allocation is attributed")
	assert.EqualValues(t, 30, attributed)
	assert.EqualValues(t, 10, inFlight, "only the unresolved ten of this requested forty belongs to the in-flight category")
	var savedBatch AdtyFundBatch
	require.NoError(t, db.First(&savedBatch, batch.Id).Error)
	assert.EqualValues(t, 20, savedBatch.Remaining, "the in-flight twenty remains held after reclaiming fifty free quota")
	var savedAllocation AdtyFundAllocation
	require.NoError(t, db.First(&savedAllocation, shares[0].AllocationID).Error)
	assert.EqualValues(t, 30, savedAllocation.ExternalAttributedQuota)
}

func TestPG18ExternalReversalAttributionAfterMatchedRefund(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not configured")
	}
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.AutoMigrate(&AdtyFundBatch{}, &AdtyFundAllocation{}))
	const userID = 44
	const tradeNo = "paid-before-external-reversal"
	batch := AdtyFundBatch{UserId: userID, Source: tradeNo, Kind: AdtyFundBatchKindPrincipal, Original: 100, Remaining: 40}
	require.NoError(t, db.Create(&batch).Error)
	// 100 consumed, 70 already reversed externally, then 40 actually
	// refunded, all matched to the prior external reversal. The sixty
	// remaining include thirty already attributed and thirty still eligible.
	allocation := AdtyFundAllocation{UserId: userID, BatchId: batch.Id, OperationId: "original-consumption",
		Held: 60, Settled: 60, ExternalAttributedQuota: 70, ExternalRefundOverlapQuota: 40}
	require.NoError(t, db.Create(&allocation).Error)
	var shares []AdtyExternalAttributedShare
	var attributed int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		shares, attributed, _, err = AttributeAdtyExternalReversalSourcesTx(tx, AdtyBalanceOwnerUser, userID, userID, tradeNo, 40)
		return err
	}))
	assert.EqualValues(t, 30, attributed)
	require.Len(t, shares, 1)
	assert.EqualValues(t, 30, shares[0].AttributedQuota)
	require.NoError(t, db.First(&allocation, allocation.Id).Error)
	assert.EqualValues(t, 100, allocation.ExternalAttributedQuota)
	assert.EqualValues(t, 40, allocation.ExternalRefundOverlapQuota)
	assert.EqualValues(t, 60, allocation.Settled)
}

func TestPG18ExternalReversalSourcePlanningDoesNotCrossPrincipalAndBonus(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not configured")
	}
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.AutoMigrate(&AdtyFundBatch{}, &AdtyFundAllocation{}))
	const userID = 45
	const tradeNo = "external-principal-bonus-isolation"
	principal := AdtyFundBatch{OwnerType: AdtyBalanceOwnerUser, OwnerId: userID, UserId: userID,
		Kind: AdtyFundBatchKindPrincipal, Source: tradeNo, Original: 30, Remaining: 0}
	bonus := AdtyFundBatch{OwnerType: AdtyBalanceOwnerUser, OwnerId: userID, UserId: userID,
		Kind: AdtyFundBatchKindBonus, Source: tradeNo, Original: 70, Remaining: 0}
	require.NoError(t, db.Create(&principal).Error)
	require.NoError(t, db.Create(&bonus).Error)
	require.NoError(t, db.Create(&[]AdtyFundAllocation{
		{OwnerType: AdtyBalanceOwnerUser, OwnerId: userID, UserId: userID, BatchId: principal.Id,
			OperationId: "principal-consume", Held: 30, Settled: 30},
		{OwnerType: AdtyBalanceOwnerUser, OwnerId: userID, UserId: userID, BatchId: bonus.Id,
			OperationId: "bonus-consume", Held: 70, Settled: 70},
	}).Error)

	var shares []AdtyExternalAttributedShare
	var consumed, inFlight int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		shares, consumed, inFlight, err = PlanAdtyExternalReversalSourcesByKindTx(tx,
			AdtyBalanceOwnerUser, int64(userID), userID, tradeNo, AdtyFundBatchKindPrincipal, 50)
		return err
	}))
	assert.EqualValues(t, 30, consumed, "principal shortage must not be satisfied by consumed bonus quota")
	assert.Zero(t, inFlight)
	require.Len(t, shares, 1)
	assert.Equal(t, AdtyFundBatchKindPrincipal, shares[0].Kind)
	assert.EqualValues(t, 30, shares[0].ConsumedQuota)
	assert.EqualValues(t, 30, shares[0].AttributedQuota)
}

func TestPG18ExternalReversalTeamReclaimsOnlyItsSourceAndKeepsReservationRecorded(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not configured")
	}
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.AutoMigrate(&AdtyTeam{}, &AdtyFundBatch{}, &AdtyFundAllocation{}))
	team := AdtyTeam{SiteId: 0, LeaderUserId: 3, Name: "external-reversal-team", Status: AdtyTeamStatusActive, SharedQuota: 50}
	require.NoError(t, db.Create(&team).Error)
	const tradeNo = "external-team-source-original"
	require.NoError(t, db.Create(&AdtyFundBatch{OwnerType: AdtyBalanceOwnerTeam, OwnerId: team.Id, Kind: "topup", Source: tradeNo, Original: 100, Remaining: 50}).Error)
	var batch AdtyFundBatch
	require.NoError(t, db.Where("owner_type = ? AND owner_id = ? AND source = ?", AdtyBalanceOwnerTeam, team.Id, tradeNo).First(&batch).Error)
	require.NoError(t, db.Create(&[]AdtyFundAllocation{
		{OwnerType: AdtyBalanceOwnerTeam, OwnerId: team.Id, BatchId: batch.Id, OperationId: "team-reserved", Held: 10, Settled: 0, Reserved: true},
		{OwnerType: AdtyBalanceOwnerTeam, OwnerId: team.Id, BatchId: batch.Id, OperationId: "team-consumed", Held: 40, Settled: 10},
	}).Error)

	var before int64
	var shares []AdtyExternalReversalBatchShare
	var attributed []AdtyExternalAttributedShare
	var consumed, inFlight int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		before, shares, err = ReclaimAdtyExternalReversalTeamLotTx(tx, &team, tradeNo, 60)
		return err
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		attributed, consumed, inFlight, err = AttributeAdtyExternalReversalSourcesTx(tx, AdtyBalanceOwnerTeam, team.Id, 0, tradeNo, 40)
		return err
	}))
	assert.EqualValues(t, 50, before, "the caller needs the locked pre-deduction team balance for its immutable ledger")
	require.Len(t, shares, 1)
	assert.EqualValues(t, 50, shares[0].Taken, "reclaim is capped by this original source lot, not the requested total")
	assert.EqualValues(t, 10, shares[0].Held, "the source reservation remains visible as in-flight evidence")
	assert.EqualValues(t, 30, consumed, "only non-reserved, not-yet-returned original consumption is attributable")
	assert.EqualValues(t, 10, inFlight, "a live team reservation is not mistaken for either consumption or returned quota")
	require.Len(t, attributed, 1)
	assert.EqualValues(t, 30, attributed[0].AttributedQuota)
	var saved AdtyFundBatch
	require.NoError(t, db.First(&saved, batch.Id).Error)
	assert.Zero(t, saved.Remaining)
	assert.EqualValues(t, 50, saved.Reclaimed)
	var lockedTeam AdtyTeam
	require.NoError(t, db.First(&lockedTeam, team.Id).Error)
	assert.EqualValues(t, 50, lockedTeam.SharedQuota, "the helper leaves shared balance/ledger mutation to the enclosing external-reversal transaction")
}

func TestPG18ExternalReversalUsesOriginalCumulativeBonusAndDoesNotChangeRefundContract(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not configured")
	}
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.AutoMigrate(&PaymentOrder{}, &AdtyFinancialAdjustment{}))
	order := PaymentOrder{TradeNo: "external-bonus-cumulative", UserId: 11, Business: AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, Provider: PaymentProviderAdtyEpay, FaceUSD: decimal.NewFromInt(100),
		BonusUSD: decimal.NewFromInt(10), CreditQuota: 55_000_000, PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USD"}
	require.NoError(t, db.Create(&order).Error)
	for i, amount := range []string{"40", "60", "100"} {
		var saved *AdtyFinancialAdjustment
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			var locked PaymentOrder
			if err := lockForUpdate(tx).First(&locked, order.Id).Error; err != nil {
				return err
			}
			var err error
			saved, _, err = PrepareAdtyExternalReversalTx(tx, &locked, AdtyExternalReversalInput{
				TradeNo: order.TradeNo, ExternalEventID: "bonus-cumulative-" + amount, CumulativeExternalAmount: amount,
				ExternalCurrency: "USD", Proof: "verified bonus evidence", Reason: "verified external reversal",
				IdempotencyKey: "bonus-cumulative-" + amount, Actor: AdtyRefundActor{OperatorID: 1, Role: common.RoleRootUser}})
			return err
		}))
		require.NotNil(t, saved.ReversalDetails.Data)
		assert.EqualValues(t, []int64{0, 2_000_000, 3_000_000}[i], saved.ReversalDetails.Data.PriorBonusQuota)
		assert.EqualValues(t, []int64{2_000_000, 3_000_000, 5_000_000}[i], saved.ReversalDetails.Data.CumulativeBonusQuota)
	}
	var unchanged PaymentOrder
	require.NoError(t, db.First(&unchanged, order.Id).Error)
	assert.Zero(t, unchanged.RefundQuota)
	assert.True(t, unchanged.BonusUSD.Equal(decimal.NewFromInt(10)))
}
