package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestAdtyPG18PreCutoverInviteEstimateUsesCapturedAcceptanceTerms(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).
		Update("quota", 2*common.FixedQuotaPerUnit).Error)

	const operationKey = "request:pre-cutover-legacy-invite-estimate"
	operation, err := model.ReserveBillingOperationChecked(model.BillingOperation{
		OperationKey: operationKey, UserId: 12, SiteId: r.site,
	}, 0, true)
	require.NoError(t, err)
	require.NotNil(t, operation.SiteInviteFunding.Data)
	require.Equal(t, model.SiteInviteFundingLegacy, operation.SiteInviteFunding.Data.Version)
	require.True(t, operation.SiteInviteFunding.Data.TermsCaptured)
	require.True(t, operation.SiteInviteFunding.Data.Rate.Equal(decimal.RequireFromString("0.1")))
	require.Zero(t, operation.SiteInviteFunding.Data.EarningsUSD.Sign()+operation.SiteInviteFunding.Data.MarginUSD.Sign())

	acceptedAt := time.Now().Unix()
	require.NoError(t, db.Model(&operation).Updates(map[string]any{
		"state": model.BillingSettled, "actual_quota": common.FixedQuotaPerUnit,
	}).Error)
	r.event(t, operationKey, 10, acceptedAt)
	var site model.AdtySite
	require.NoError(t, db.First(&site, r.site).Error)
	require.Zero(t, site.InviteFundingStartedAtUS, "this acceptance belongs to the legacy mode")

	amount, err := GetAdtySiteInvitePendingHourUSD(r.site, 11)
	require.NoError(t, err)
	require.Equal(t, "1", amount.String())
	r.rate(t, 25)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: r.site, Enabled: false, Rate: decimal.Zero,
	}))
	amount, err = GetAdtySiteInvitePendingHourUSD(r.site, 11)
	require.NoError(t, err)
	require.Equal(t, "1", amount.String(), "a cutover has not occurred; the pending estimate must preserve accepted legacy rate after later edits or disable")
}

func TestAdtyPG18LegacyInviteReplayAfterFundingCutoverKeepsAcceptanceSnapshot(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	unit := common.FixedQuotaPerUnit
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).Update("quota", 2*unit).Error)

	const operationKey = "request:legacy-invite-cutover-replay"
	spec := model.BillingOperation{
		OperationKey: operationKey, UserId: 12, SiteId: r.site,
		SiteInviteQuotaCeiling: int64(unit),
	}
	accepted, err := model.ReserveBillingOperationChecked(spec, 0, true)
	require.NoError(t, err)
	require.NotNil(t, accepted.SiteInviteFunding.Data)
	require.Equal(t, model.SiteInviteFundingLegacy, accepted.SiteInviteFunding.Data.Version)
	require.True(t, accepted.SiteInviteFunding.Data.TermsCaptured)
	require.Equal(t, 11, accepted.SiteInviteFunding.Data.InviterID)
	require.True(t, accepted.SiteInviteFunding.Data.Rate.Equal(decimal.RequireFromString("0.1")))
	originalSnapshot, err := common.Marshal(accepted.SiteInviteFunding.Data)
	require.NoError(t, err)

	cutoverAt := time.Now().Add(time.Second).UnixMicro()
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).
		Update("invite_funding_started_at_us", cutoverAt).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: r.site, Enabled: true, Rate: decimal.RequireFromString("0.25"),
	}))

	replayed, err := model.ReserveBillingOperationChecked(spec, 0, true)
	require.NoError(t, err)
	require.NotNil(t, replayed.SiteInviteFunding.Data)
	replayedSnapshot, err := common.Marshal(replayed.SiteInviteFunding.Data)
	require.NoError(t, err)
	require.JSONEq(t, string(originalSnapshot), string(replayedSnapshot),
		"a post-cutover replay must retain the legacy request's acceptance-time funding snapshot")
	require.Equal(t, model.BillingReserved, replayed.State)
	require.Zero(t, replayed.ReservedQuota)

	var persisted model.BillingOperation
	require.NoError(t, db.First(&persisted, "operation_key = ?", operationKey).Error)
	persistedSnapshot, err := common.Marshal(persisted.SiteInviteFunding.Data)
	require.NoError(t, err)
	require.JSONEq(t, string(originalSnapshot), string(persistedSnapshot),
		"the replay must leave the persisted legacy snapshot unchanged")

	var holdCount int64
	require.NoError(t, db.Model(&model.AdtySiteWalletLedger{}).
		Where("site_id = ? AND type = ?", r.site, "commission_freeze").Count(&holdCount).Error)
	require.Zero(t, holdCount, "replaying a pre-cutover operation must not create a post-cutover funding hold")
}

func TestAdtyPG18LegacyInviteKeepsAcceptanceTermsAfterFundingCutover(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	unit := common.FixedQuotaPerUnit
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 12).Update("quota", 2*unit).Error)
	acceptedAt := time.Now().Unix()
	const operationKey = "request:legacy-invite-terms"
	operation, err := model.ReserveBillingOperationChecked(model.BillingOperation{
		OperationKey: operationKey, UserId: 12, SiteId: r.site,
	}, 0, true)
	require.NoError(t, err)
	require.NotNil(t, operation.SiteInviteFunding.Data)
	require.Equal(t, model.SiteInviteFundingLegacy, operation.SiteInviteFunding.Data.Version)
	blocked, err := model.HasPendingSiteInviteFundingForInviterTx(db, 11)
	require.NoError(t, err)
	require.True(t, blocked, "an eligible legacy entitlement blocks inviter deletion until it is posted")
	sites, err := model.PendingSiteInviteFundingSitesTx(db, 11)
	require.NoError(t, err)
	require.Equal(t, []int{r.site}, sites, "deletion must lock the site before rechecking the entitlement")
	_, err = model.DeleteUserById(11)
	require.ErrorIs(t, err, model.ErrUserDeleteInFlightBilling,
		"soft deletion must preserve an eligible legacy entitlement until posting")
	_, err = model.HardDeleteUserById(11)
	require.ErrorIs(t, err, model.ErrUserDeleteInFlightBilling,
		"hard deletion must preserve an eligible legacy entitlement until posting")
	var inviter model.User
	require.NoError(t, db.First(&inviter, 11).Error, "blocked deletion must keep the inviter account")
	var terms struct {
		TermsCaptured   bool            `json:"terms_captured"`
		InviterID       int             `json:"inviter_id"`
		Rate            decimal.Decimal `json:"rate"`
		ObservationDays int64           `json:"observation_days"`
		EarningsUSD     decimal.Decimal `json:"earnings_usd"`
		MarginUSD       decimal.Decimal `json:"margin_usd"`
	}
	rawTerms, err := common.Marshal(operation.SiteInviteFunding.Data)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(rawTerms, &terms))
	require.True(t, terms.TermsCaptured,
		"new pre-cutover requests must keep their acceptance terms without claiming an unfrozen hold")
	require.Equal(t, 11, terms.InviterID)
	require.True(t, terms.Rate.Equal(decimal.RequireFromString("0.1")))
	require.EqualValues(t, 0, terms.ObservationDays)
	require.True(t, terms.EarningsUSD.IsZero())
	require.True(t, terms.MarginUSD.IsZero())

	require.NoError(t, db.Model(&operation).Updates(map[string]any{
		"state": model.BillingSettled, "actual_quota": unit,
	}).Error)
	r.event(t, operationKey, 10, acceptedAt)
	cutoverAt := time.Now().Add(time.Second).UnixMicro()
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).
		Updates(map[string]any{
			"invite_funding_started_at_us": cutoverAt,
			"observation_days":             int64(45),
			"pending_coverage_cap":         decimal.RequireFromString("0.01"),
		}).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: r.site, Enabled: false, Rate: decimal.Zero,
	}))
	estimate, err := GetAdtySiteInvitePendingHourUSD(r.site, 11)
	require.NoError(t, err)
	require.True(t, estimate.Equal(decimal.NewFromInt(1)),
		"the pending estimate must use the captured legacy rate after current policy changes")

	_, err = settleSiteInviteConsumeHourTx("legacy-frozen-terms", acceptedAt+7200, acceptedAt+7200, r.site)
	require.NoError(t, err)
	var commission model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND source_trade_no = ?",
		model.ReferralProgramSiteInvite, "site_invite_legacy:"+operationKey).First(&commission).Error)
	require.True(t, commission.Rate.Equal(decimal.RequireFromString("0.1")))
	require.True(t, commission.CommissionAmount.Equal(decimal.NewFromInt(1)))
	require.EqualValues(t, 0, commission.ObservationDays)
	require.Nil(t, commission.PendingCoverageCap, "the accepted nil cap remains unlimited FIFO")
	require.Equal(t, model.AdtySiteCommissionAvailable, commission.Status)
	require.Equal(t, "1", commission.EarningsHoldUSD.String())
	var event model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.Where("operation_key = ? AND direction = ?", operationKey, "spend").First(&event).Error)
	require.True(t, event.Settled)
	require.True(t, event.Metadata != "" && event.Metadata != failedTaskCommission)
	blocked, err = model.HasPendingSiteInviteFundingForInviterTx(db, 11)
	require.NoError(t, err)
	require.False(t, blocked, "posting removes the legacy entitlement from the deletion guard")
}

func TestAdtyPG18PreDeploymentLegacyInviteWithoutTermsStaysUnsettledForReview(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	now := time.Now().Unix()
	const operationKey = "request:legacy-invite-without-terms"
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: operationKey, UserId: 12, SiteId: r.site, Kind: "request", State: model.BillingSettled,
		SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{Data: &model.SiteInviteFundingSnapshot{
			Version: model.SiteInviteFundingLegacy, Reason: "pre_cutover",
		}},
	}).Error)
	r.event(t, operationKey, 10, now-3600)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).
		Update("invite_funding_started_at_us", time.Now().UnixMicro()).Error)

	_, estimateErr := GetAdtySiteInvitePendingHourUSD(r.site, 11)
	require.ErrorIs(t, estimateErr, errReferralRefundNeedsReview,
		"the pending estimate must surface legacy requests whose accepted terms cannot be recovered")
	_, err := settleSiteInviteConsumeHourTx("legacy-unrecoverable-terms", now+3600, now+3600, r.site)
	require.ErrorIs(t, err, errReferralRefundNeedsReview,
		"pre-upgrade requests lack per-operation evidence; do not apply current terms or silently discard them")
	var event model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.Where("operation_key = ? AND direction = ?", operationKey, "spend").First(&event).Error)
	require.False(t, event.Settled, "an unresolved legacy entitlement must stay visible for reconciliation")
	var count int64
	require.NoError(t, db.Model(&model.ReferralCommission{}).
		Where("program_kind = ? AND invitee_user_id = ?", model.ReferralProgramSiteInvite, 12).
		Count(&count).Error)
	require.Zero(t, count)
}
