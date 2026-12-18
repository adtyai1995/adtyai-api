package service

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R7_01_MainReferralImmediateSettleDefersUnderReviewingAnomaly(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
	)

	setTestReferralFreezeDays(t, 0)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
	}))
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "false"})
	})

	for _, u := range []model.User{
		{Id: 97001, Username: "r7_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 97002, Username: "r7_invitee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	aff := model.ReferralAffiliate{
		SiteId:            0,
		UserId:            97001,
		InviteCode:        "R7IMM",
		Status:            model.ReferralAffiliateStatusApproved,
		SettlementEnabled: true,
	}
	require.NoError(t, db.Create(&aff).Error)
	binding := model.ReferralBinding{
		SiteId:        0,
		AffiliateId:   aff.Id,
		InviterUserId: aff.UserId,
		InviteeUserId: 97002,
	}
	require.NoError(t, db.Create(&binding).Error)
	acct := model.AdtyAccount{
		Domain:  model.AdtyAccountDomainMainReferral,
		SiteId:  0,
		OwnerId: int64(aff.Id),
		UserId:  aff.UserId,
		Kind:    "commission",
	}
	require.NoError(t, db.Create(&acct).Error)
	offsetKey := fmt.Sprintf("mref:%d:%d", aff.Id, 97002)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeMainReferral,
		OwnerKey:           offsetKey,
		PendingNegativeUSD: decimal.NewFromInt(3),
	}).Error)

	// Open an invitee-scoped reviewing anomaly on U2 (97002).
	anom := model.AdtyAnomalyDisposition{
		Kind:      AdtyAnomalyBalanceLedgerGap,
		Ref:       "user:97002",
		SiteId:    0,
		AccountId: 97002,
		Status:    "reviewing",
	}
	require.NoError(t, db.Create(&anom).Error)

	now := time.Now().Unix()
	batch := referralConsumeBatch{
		ids:  []int64{101},
		base: decimal.NewFromInt(100),
	}
	var didSettle bool
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return settleMainReferralBatchTx(tx, &batch, binding, "2026-12-18T02", now, &didSettle)
	}))
	require.NotEmpty(t, batch.tradeNo)

	// Commission must be deferred to pending (SettleAt=now, AvailableAt=0), NOT immediately available,
	// and must NOT consume PendingNegativeUSD or credit Balance while reviewing is active.
	var comm model.ReferralCommission
	require.NoError(t, db.Where("source_trade_no = ?", batch.tradeNo).First(&comm).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, comm.Status)
	assert.Equal(t, now, comm.SettleAt)
	assert.Equal(t, int64(0), comm.AvailableAt)

	var afterAcct model.AdtyAccount
	require.NoError(t, db.First(&afterAcct, acct.Id).Error)
	assert.True(t, afterAcct.Balance.IsZero(), "Available balance must remain zero under reviewing anomaly")
	assert.True(t, afterAcct.PendingUSD.Equal(decimal.NewFromInt(10)), "PendingUSD must hold deferred commission")

	var afterOffset model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeMainReferral, offsetKey).First(&afterOffset).Error)
	assert.True(t, afterOffset.PendingNegativeUSD.Equal(decimal.NewFromInt(3)), "PendingNegativeUSD must not be consumed under reviewing anomaly")

	// Once the reviewing anomaly closes, the hourly settlement pass must net the $3 offset and release $7 to available Balance.
	require.NoError(t, db.Model(&model.AdtyAnomalyDisposition{}).Where("id = ?", anom.Id).Update("status", "resolved").Error)
	zeroSite := 0
	settled, err := RunReferralSettlementOnceForSite(now, 50, &zeroSite)
	require.NoError(t, err)
	assert.Equal(t, 1, settled)

	require.NoError(t, db.First(&comm, comm.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusAvailable, comm.Status)
	assert.True(t, comm.CommissionAmount.Equal(decimal.NewFromInt(7)))
	assert.True(t, comm.OffsetAppliedUSD.Equal(decimal.NewFromInt(3)))

	require.NoError(t, db.First(&afterAcct, acct.Id).Error)
	assert.True(t, afterAcct.Balance.Equal(decimal.NewFromInt(7)))
	assert.True(t, afterAcct.PendingUSD.IsZero())

	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeMainReferral, offsetKey).First(&afterOffset).Error)
	assert.True(t, afterOffset.PendingNegativeUSD.IsZero())
}

func TestModeF_R7_02_ExternalReversalBlocksOnPartnerCommissionSourceTradeNoReviewing(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.PaymentOrder{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AdtyFinancialAdjustment{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyCommissionOffset{},
		&model.AuditIntent{},
	)

	for _, u := range []model.User{
		{Id: 97101, Username: "r7_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
		{Id: 97102, Username: "r7_parent_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 97103, Username: "r7_child_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 97104, Username: "r7_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 9712},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	parentSite := model.AdtySite{Id: 9711, Subdomain: "r7-parent", OwnerUserId: 97102, Status: model.AdtySiteStatusActive}
	childSite := model.AdtySite{Id: 9712, Subdomain: "r7-child", OwnerUserId: 97103, ReferrerSiteId: 9711, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&parentSite).Error)
	require.NoError(t, db.Create(&childSite).Error)

	order := model.PaymentOrder{
		UserId:       97104,
		SiteId:       childSite.Id,
		TradeNo:      "R7-EXT-ORDER-1",
		Provider:     model.PaymentProviderAdtyBEpusdt,
		FaceUSD:      decimal.NewFromInt(10),
		PayAmount:    decimal.NewFromInt(10),
		PayCurrency:  "USD",
		PaidAmount:   decimal.NewFromInt(10),
		PaidCurrency: "USD",
		CreditQuota:  5_000_000,
		Status:       common.TopUpStatusSuccess,
	}
	require.NoError(t, db.Create(&order).Error)

	childSiteID := childSite.Id
	batch := model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser,
		OwnerId:   97104,
		UserId:    97104,
		SiteId:    &childSiteID,
		Kind:      model.AdtyFundBatchKindPrincipal,
		Source:    order.TradeNo,
		Original:  5_000_000,
		Remaining: 0,
	}
	require.NoError(t, db.Create(&batch).Error)
	require.NoError(t, db.Create(&model.AdtyFundAllocation{
		OwnerType:   model.AdtyBalanceOwnerUser,
		OwnerId:     97104,
		UserId:      97104,
		BatchId:     batch.Id,
		OperationId: "request:r7-ext-sale-1",
		Kind:        model.AdtyFundBatchKindPrincipal,
		Source:      order.TradeNo,
		Settled:     5_000_000,
	}).Error)

	partnerComm := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
		HourSlot:           "2026-12-18T02",
		ReferrerSiteId:     parentSite.Id,
		ReferredSiteId:     childSite.Id,
		SupplyNetUSD:       decimal.NewFromInt(10),
		RatePercent:        decimal.NewFromInt(10),
		GrossCommissionUSD: decimal.NewFromInt(1),
		Status:             "settled",
	})
	require.NoError(t, db.Create(&partnerComm).Error)
	require.NotEmpty(t, partnerComm.SourceTradeNo)

	zero := decimal.Zero
	sale := model.AdtySiteEarningEvent{
		SiteId:       childSite.Id,
		UserId:       97104,
		OperationKey: "request:r7-ext-sale-1",
		HourSlot:     "2026-12-18T02",
		Quota:        5_000_000,
		Projected:    true,
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{
			Data: &model.AdtyPartnerEventAccounting{
				Version: 1,
				Settled: true,
				Basis: &model.AdtyPartnerSpendBasis{
					CommissionID:     partnerComm.Id,
					Quota:            5_000_000,
					EligibleQuota:    5_000_000,
					SupplyUSD:        decimal.NewFromInt(10),
					GrossUSD:         decimal.NewFromInt(1),
					RatePercent:      decimal.NewFromInt(10),
					PostedSupplyUSD:  decimal.NewFromInt(10),
					PostedGrossUSD:   decimal.NewFromInt(1),
					ReversedGrossUSD: &zero,
				},
			},
		},
	}
	require.NoError(t, db.Create(&sale).Error)

	// Reviewing anomaly scoped strictly to the site_partner commission's SourceTradeNo.
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:      AdtyAnomalyBalanceLedgerGap,
		Ref:       "partner-comm:" + partnerComm.SourceTradeNo,
		SiteId:    parentSite.Id,
		AccountId: parentSite.OwnerUserId,
		OrderRef:  partnerComm.SourceTradeNo,
		Status:    "reviewing",
	}).Error)

	_, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo:                  order.TradeNo,
		ExternalEventID:          "ext-rev-r7-02",
		CumulativeExternalAmount: "10",
		ExternalCurrency:         "USD",
		Proof:                    "cb-r7-1",
		Reason:                   "provider chargeback",
		IdempotencyKey:           "r7-ext-rev-idem-1",
		Actor:                    model.AdtyRefundActor{OperatorID: 97101, Role: common.RoleRootUser},
	})
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
}

func TestModeF_R7_03_MarkSiteCommissionCoveredZeroObservationDefersUnderReviewing(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
	)

	site := model.AdtySite{Id: 9721, Subdomain: "r7-zero-obs", OwnerUserId: 97201, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain:  model.AdtyAccountDomainSiteOwner,
		SiteId:  site.Id,
		OwnerId: int64(site.Id),
		Kind:    model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(50),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain:  model.AdtyAccountDomainSiteOwner,
		SiteId:  site.Id,
		OwnerId: int64(site.Id),
		Kind:    model.AdtySiteWalletMargin,
		Balance: decimal.Zero,
	}).Error)

	// Row 1: restricted inviter (97210) with observation_days = 0.
	row1 := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           site.Id,
		AffiliateUserId:  97210,
		InviteeUserId:    97220,
		SourceTradeNo:    "r7-zero-obs-1",
		CommissionAmount: decimal.NewFromInt(10),
		CoveredUSD:       decimal.NewFromInt(10),
		EarningsHoldUSD:  decimal.NewFromInt(10),
		ObservationDays:  0,
		Status:           model.AdtySiteCommissionPendingCoverage,
	}
	require.NoError(t, db.Create(&row1).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:      AdtyAnomalyBalanceLedgerGap,
		Ref:       "user:97210",
		SiteId:    site.Id,
		AccountId: 97210,
		Status:    "reviewing",
	}).Error)

	now := time.Now()
	invRow := row1.ToAdtySiteInviteCommission()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := markSiteCommissionCovered(tx, &invRow, now, 0)
		return err
	}), "observation_days==0 cover must keep commission covered rather than aborting caller tx on reviewing restriction")

	var after model.ReferralCommission
	require.NoError(t, db.First(&after, row1.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, after.Status, "restricted row must remain durably covered awaiting release")
	assert.Equal(t, now.Unix(), after.AvailableAt)
}

func TestModeF_R7_04_PartnerCommissionVoidAndStopRespectReviewingAnomalies(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditIntent{},
	)

	parent := model.AdtySite{Id: 9731, Subdomain: "r7-void-parent", OwnerUserId: 97301, Status: model.AdtySiteStatusActive}
	child := model.AdtySite{Id: 9732, Subdomain: "r7-void-child", OwnerUserId: 97302, ReferrerSiteId: parent.Id, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)

	comm := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
		HourSlot:           "2026-12-18T03",
		ReferrerSiteId:     parent.Id,
		ReferredSiteId:     child.Id,
		SupplyNetUSD:       decimal.NewFromInt(100),
		RatePercent:        decimal.NewFromInt(10),
		GrossCommissionUSD: decimal.NewFromInt(10),
		Status:             model.ReferralCommissionStatusPending,
		AvailableAt:        time.Now().Add(24 * time.Hour).Unix(),
	})
	require.NoError(t, db.Create(&comm).Error)

	anom := model.AdtyAnomalyDisposition{
		Kind:      AdtyAnomalyBalanceLedgerGap,
		Ref:       "partner-void:" + comm.SourceTradeNo,
		SiteId:    parent.Id,
		AccountId: parent.OwnerUserId,
		OrderRef:  comm.SourceTradeNo,
		Status:    "reviewing",
	}
	require.NoError(t, db.Create(&anom).Error)

	// 1. Single partner commission void MUST be rejected.
	_, err := VoidAdtySitePartnerCommissionWithAudit(int64(comm.Id), 1, "test void")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 2. Stop partner referral with VoidPending=true MUST be rejected and roll back stop.
	_, _, err = ManageAdtySitePartnerReferralWithAudit(child.Id, 1, AdtySitePartnerManageInput{
		Stop:        true,
		VoidPending: true,
		Reason:      "test stop void",
	})
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	var afterComm model.ReferralCommission
	require.NoError(t, db.First(&afterComm, comm.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, afterComm.Status)

	var afterChild model.AdtySite
	require.NoError(t, db.First(&afterChild, child.Id).Error)
	assert.Equal(t, int64(0), afterChild.ReferrerStoppedAt, "stop must roll back when VoidPending is restricted")
}

func TestModeF_R7_06_StatusCodeMappingValidationAndRuntimeBounds(t *testing.T) {
	// Valid mappings
	for _, valid := range []string{"", "{}", `{"429": 503}`, `{"500": "502", "400": 422}`} {
		assert.NoError(t, ValidateStatusCodeMapping(valid), "expected valid mapping: %s", valid)
	}
	// Invalid mappings (out of [100,599], zero/negative, non-integer, malformed JSON, non-object)
	for _, invalid := range []string{
		"null",
		"[]",
		"{bad",
		`{"500": 0}`,
		`{"500": -1}`,
		`{"500": 99}`,
		`{"500": 600}`,
		`{"502": 5002}`,
		`{"500": "99"}`,
		`{"500": "5002"}`,
		`{"500": 502.5}`,
		`{"99": 500}`,
		`{"600": 500}`,
		`{"abc": 500}`,
		`{" 500": 502}`,
	} {
		err := ValidateStatusCodeMapping(invalid)
		require.Error(t, err, "expected invalid mapping to fail: %s", invalid)
		assert.Equal(t, "Status code mapping must use valid HTTP status codes", err.Error())
	}

	// Runtime ResetStatusCode must ignore out-of-range mapped values instead of producing panic/200 codes.
	for _, badMapping := range []string{`{"500": 0}`, `{"500": 99}`, `{"500": 5002}`, `{"500": 600}`} {
		apiErr := &types.NewAPIError{StatusCode: http.StatusInternalServerError}
		ResetStatusCode(apiErr, badMapping)
		assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode, "out-of-range mapping %s must be ignored", badMapping)
	}
	validErr := &types.NewAPIError{StatusCode: http.StatusTooManyRequests}
	ResetStatusCode(validErr, `{"429": 503}`)
	assert.Equal(t, http.StatusServiceUnavailable, validErr.StatusCode)
}
