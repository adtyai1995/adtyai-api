package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestAdtyPG18SiteInviteFundingViewAndManualResume(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.Less(t, version, 190000, "PostgreSQL 18.x required")
	t.Logf("server_version_num=%d", version)

	owner, site := createR37SiteWithOwner(t, db, "funding_view")
	customer := createR37SiteCustomer(t, db, site.Id, "funding_view_customer")
	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id, AdtySiteMarketingUpdate{
		Enabled: boolPtr(true), Rate: strPtr("0.2"),
	}))
	require.NoError(t, db.Model(&site).Update("invite_funding_paused", true).Error)
	earnings := db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings)
	require.NoError(t, earnings.Update("balance", 0).Error)
	require.ErrorIs(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id,
		AdtySiteMarketingUpdate{Enabled: boolPtr(true)}), ErrAdtySiteReferralNoFunding)
	getView := func() map[string]any {
		t.Helper()
		view, err := LoadAdtyOwnerSiteReferral(site.Id, owner.Id)
		require.NoError(t, err)
		data, err := common.Marshal(view)
		require.NoError(t, err)
		var response map[string]any
		require.NoError(t, common.Unmarshal(data, &response))
		return response
	}
	view := getView()
	require.Equal(t, "paused", view["funding_status"])
	require.Equal(t, "insufficient_funding", view["funding_pause_reason"])
	require.Equal(t, "0", view["available_funding_usd"])

	require.NoError(t, earnings.Updates(map[string]any{
		"balance": decimal.RequireFromString("4.25000001"), "frozen_usd": 1,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{"balance": 100, "cycle_tier_usd": 100, "cycle_used_usd": 88}).Error)
	require.NoError(t, AuthorizeAdtySiteCommissionMargin(site.Id, true))

	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id,
		AdtySiteMarketingUpdate{Rate: strPtr("0.21")}))
	view = getView()
	require.Equal(t, "paused", view["funding_status"], "funding and settings changes never resume automatically")
	require.Equal(t, true, view["enabled"], "funding pause is independent of the owner switch")
	require.Equal(t, "3.25000001", view["available_earnings_usd"])
	require.Equal(t, "2", view["available_margin_usd"])
	require.Equal(t, "5.25000001", view["available_funding_usd"])

	profile, err := GetAdtySiteCustomerReferralProfile(customer.Id)
	require.NoError(t, err)
	profileJSON, err := common.Marshal(profile)
	require.NoError(t, err)
	var customerView map[string]any
	require.NoError(t, common.Unmarshal(profileJSON, &customerView))
	require.Equal(t, true, customerView["funding_paused"])
	for _, field := range []string{"available_earnings_usd", "available_margin_usd", "available_funding_usd", "reserved_funding_usd", "funding_pause_reason"} {
		require.NotContains(t, customerView, field)
	}

	require.NoError(t, db.Model(&site).Update("settle_hold_reason", model.AdtyHoldOperatingShortfall).Error)
	view = getView()
	require.Equal(t, "paused", view["funding_status"])
	require.Equal(t, "settlement_hold", view["funding_pause_reason"])
	require.ErrorIs(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id,
		AdtySiteMarketingUpdate{Enabled: boolPtr(true)}), ErrAdtySiteSettlementHeld)
	require.NoError(t, db.First(&site, site.Id).Error)
	require.True(t, site.InviteFundingPaused)
	require.True(t, site.HasAdtySettlementHold())

	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id,
		AdtySiteMarketingUpdate{Enabled: boolPtr(false)}))
	view = getView()
	require.Equal(t, "disabled", view["funding_status"])
	require.Equal(t, "settlement_hold", view["funding_pause_reason"])

	require.NoError(t, db.Model(&site).Update("settle_hold_reason", "").Error)
	require.NoError(t, SaveAdtyOwnerSiteMarketing(site.Id, owner.Id,
		AdtySiteMarketingUpdate{Enabled: boolPtr(true)}))
	view = getView()
	require.Equal(t, "ready", view["funding_status"])
	require.Equal(t, "", view["funding_pause_reason"])
	profile, err = GetAdtySiteCustomerReferralProfile(customer.Id)
	require.NoError(t, err)
	profileJSON, err = common.Marshal(profile)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(profileJSON, &customerView))
	require.Equal(t, false, customerView["funding_paused"])
}

func TestAdtyPG18SiteInviteFundingViewCountsOnlyOutstandingHolds(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}))
	owner, site := createR37SiteWithOwner(t, db, "outstanding_funding")
	require.NoError(t, db.Model(&site).Update("invite_funding_started_at_us", time.Now().UnixMicro()).Error)
	for _, tc := range []struct {
		key, state, earnings, margin string
		siteID                       int
		posted                       bool
	}{
		{"open", model.BillingReserved, "12.00000001", "4.5", site.Id, false},
		{"delivered", model.BillingSettled, "0.2", "0", site.Id, false},
		{"posted", model.BillingSettled, "13", "0", site.Id, true},
		{"refunded", model.BillingRefunded, "15", "0", site.Id, false},
		{"other-site", model.BillingReserved, "16", "0", site.Id + 100, false},
	} {
		require.NoError(t, db.Create(&model.BillingOperation{
			OperationKey: tc.key, UserId: owner.Id, SiteId: tc.siteID, Kind: "request", State: tc.state,
			SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{Data: &model.SiteInviteFundingSnapshot{
				Version: model.SiteInviteFundingV1, Posted: tc.posted,
				EarningsUSD: decimal.RequireFromString(tc.earnings), MarginUSD: decimal.RequireFromString(tc.margin),
			}},
		}).Error)
	}
	view, err := LoadAdtyOwnerSiteReferral(site.Id, owner.Id)
	require.NoError(t, err)
	data, err := common.Marshal(view)
	require.NoError(t, err)
	var response map[string]any
	require.NoError(t, common.Unmarshal(data, &response))
	require.Equal(t, "16.70000001", response["reserved_funding_usd"])
}

func TestAdtyPG18SiteInviteEstimateUsesOriginalFundingDecision(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 22)
	start := time.Now().Add(-time.Minute)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", r.site).
		Update("invite_funding_started_at_us", start.UnixMicro()).Error)
	for _, tc := range []struct {
		key, rate, reason string
		usd               int64
	}{
		{"funded", "0.1", "", 10},
		{"unfunded", "0.3", "insufficient_funding", 50},
	} {
		require.NoError(t, db.Create(&model.BillingOperation{
			OperationKey: tc.key, UserId: 12, SiteId: r.site, Kind: "request", State: model.BillingSettled,
			SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{Data: &model.SiteInviteFundingSnapshot{
				Version: model.SiteInviteFundingV1, InviterID: 11, Rate: decimal.RequireFromString(tc.rate), Reason: tc.reason,
			}},
		}).Error)
		r.event(t, tc.key, tc.usd, start.Add(time.Second).Unix())
	}
	check := func() {
		t.Helper()
		amount, err := GetAdtySiteInvitePendingHourUSD(r.site, 11)
		require.NoError(t, err)
		require.Equal(t, "1", amount.String(), "only the $10 covered spend earns the original 10%%")
	}
	r.rate(t, 25)
	check()
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: r.site, Rate: decimal.RequireFromString("0.25"), Enabled: false,
	}))
	check()
	r.event(t, "funded-refund", -4, start.Add(2*time.Second).Unix())
	refundSources, err := common.Marshal(referralRefundSources{Sources: map[string]int64{"funded": 4 * common.FixedQuotaPerUnit}})
	require.NoError(t, err)
	refund := db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "funded-refund")
	require.NoError(t, refund.Update("metadata", string(refundSources)).Error)
	amount, err := GetAdtySiteInvitePendingHourUSD(r.site, 11)
	require.NoError(t, err)
	require.Equal(t, "0.6", amount.String(), "the original $10 spend less its $4 refund earns the original 10%%")

	require.NoError(t, refund.Update("metadata", "").Error)
	estimate, err := ReferralProfileEstimate(GetAdtySiteInvitePendingHourUSD(r.site, 11))
	require.NoError(t, err)
	require.True(t, estimate.PendingHourNeedsReview)
	require.Empty(t, estimate.PendingHourUSD)

	require.NoError(t, refund.Update("settled", true).Error)
	require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "funded").Update("settled", true).Error)
	amount, err = GetAdtySiteInvitePendingHourUSD(r.site, 11)
	require.NoError(t, err)
	require.True(t, amount.IsZero(), "the remaining unfunded spend never earns commission")
}
